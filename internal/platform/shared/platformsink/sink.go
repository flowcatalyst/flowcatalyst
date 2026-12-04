// Package platformsink implements usecasepgx.Sink for the platform itself.
//
// Where the consumer-app SDK uses outboxpgx.Sink (writes to
// outbox_messages for eventual forwarding via fc-outbox-processor),
// the platform writes domain events and audit logs *directly* to
// msg_events and aud_logs. The platform IS the platform — there's
// no outbox to hop through.
//
// This Sink lives in internal/platform/, not in pkg/fcsdk/, because it's
// platform-specific (writes platform-owned tables) and never imported
// by consumer apps.
package platformsink

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// routerConfigHook is called, if set, when a domain event is written that can
// change the router's configuration document: a client, dispatch pool or
// subscription was created, changed or removed (F29). The in-process router
// (the unified server, fcdev) sets it to Nudge its config source so a new
// client's dispatch queue is consumed in about a second instead of at the next
// poll. It runs inside the writing transaction, so it must only signal; the
// router waits a moment before it fetches. A deployment whose router is a
// separate process polls the (conditional) document instead.
var routerConfigHook atomic.Pointer[func()]

// SetRouterConfigHook registers fn (nil removes it).
func SetRouterConfigHook(fn func()) {
	if fn == nil {
		routerConfigHook.Store(nil)
		return
	}
	routerConfigHook.Store(&fn)
}

// affectsRouterConfig reports whether an event of this type can change the
// router-config document (dispatch.DocumentBuilder reads clients, dispatch
// pools and subscriptions).
func affectsRouterConfig(eventType string) bool {
	for _, family := range []string{
		"platform:admin:client:",
		"platform:admin:dispatch-pool:",
		"platform:admin:dispatch-pools:",
		"platform:admin:subscription:",
	} {
		if strings.HasPrefix(eventType, family) {
			return true
		}
	}
	return false
}

// Sink writes events and audit rows to the platform's own tables.
// Satisfies usecasepgx.Sink.
type Sink struct {
	// payloads decides the shape an event is written in
	// (payloadstore.Service.TableWrites) and prepares its payload row. nil:
	// the legacy shape. Set once at startup (UsePayloads), before the sink
	// writes anything.
	payloads *payloadstore.Service
}

// New constructs the platform sink.
func New() *Sink { return &Sink{} }

// UsePayloads gives the sink the payload service that decides whether an
// event's data is written to msg_payloads (docs/payload-offload-design.md,
// section 10). Called once at startup, before the sink writes anything;
// returns s.
func (s *Sink) UsePayloads(p *payloadstore.Service) *Sink {
	s.payloads = p
	return s
}

// Compile-time check that *Sink satisfies usecasepgx.Sink.
var _ usecasepgx.Sink = (*Sink)(nil)

// WriteEvent inserts the domain event into msg_events, in the transaction of
// the use case that raised it.
//
// An event that can change what the platform says about a client to an
// application (clientlifecycle.Concern) is announced in the same transaction:
// the revisions of the pairs it concerns rise and one
// platform:lifecycle:client:changed is written per application, addressed to
// it (docs/client-lifecycle-spec.md section 4.2).
func (s *Sink) WriteEvent(ctx context.Context, tx *usecasepgx.DbTx, event usecase.DomainEvent) error {
	if err := s.writeEvent(ctx, tx.Inner(), event); err != nil {
		return err
	}
	if cp, ok := event.(copied); ok {
		for _, c := range cp.AddressedCopies() {
			if err := s.writeEvent(ctx, tx.Inner(), c); err != nil {
				return err
			}
		}
	}
	c, ok := event.(clientlifecycle.Concern)
	if !ok {
		return nil
	}
	announcements, err := clientlifecycle.Announce(ctx, tx.Inner(), event, c.LifecycleConcern())
	if err != nil {
		slog.Error("client lifecycle announcement failed", "event_type", event.EventType(), "err", err)
		return fmt.Errorf("client lifecycle announcement: %w", err)
	}
	for _, a := range announcements {
		if err := s.writeEvent(ctx, tx.Inner(), a); err != nil {
			return err
		}
	}
	return nil
}

// WriteEventTx writes an event that is not a use case's (a mail delivery's outcome,
// docs/mail-spec.md section 9) in the caller's transaction: the event and its addressed copies,
// no audit row (the record is the caller's own row).
func (s *Sink) WriteEventTx(ctx context.Context, tx pgx.Tx, event usecase.DomainEvent) error {
	if err := s.writeEvent(ctx, tx, event); err != nil {
		return err
	}
	if cp, ok := event.(copied); ok {
		for _, c := range cp.AddressedCopies() {
			if err := s.writeEvent(ctx, tx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// clientScoped is an event written for one client (msg_events.client_id): its dispatch jobs carry
// the client (X-FlowCatalyst-Client), so the receiving application handles it in that client's
// context. The mail outcomes (docs/mail-spec.md section 9). Every other platform event has none.
type clientScoped interface {
	EventClientID() string
}

// copied is an event the platform also writes once per application it
// concerns, each copy addressed to its application: the field revocations
// (fieldidentity.Event.AddressedCopies; docs/client-lifecycle-spec.md section
// 4.5). The event itself is the record, which only console subscriptions and
// the platform's own receive (platformevents.ApplicationMayReceive).
type copied interface {
	AddressedCopies() []usecase.DomainEvent
}

// addressed is an event delivered only to the subscriptions of one
// application (msg_events.audience_application_code; the fan-out's rule).
type addressed interface {
	AudienceApplicationCode() string
}

// writeEvent inserts one event row.
//
// With the payload table written (payloadstore.Service.TableWrites) the data
// is a msg_payloads row inserted in the same statement as the event row,
// which carries its payload_id and no data. The payload store is never
// called: this runs inside the use case's transaction, so the row always
// holds the bytes (payloadstore.Service.PrepareInline), and data larger than
// the database takes (FC_PAYLOAD_INLINE_MAX_BYTES) fails the write, and with
// it the use case.
func (s *Sink) writeEvent(ctx context.Context, tx pgx.Tx, event usecase.DomainEvent) error {
	data, err := event.ToDataJSON()
	if err != nil {
		return fmt.Errorf("marshal data: %w", err)
	}
	if len(data) == 0 {
		data = []byte(`{}`)
	}

	contextData, err := json.Marshal([]map[string]string{
		{"key": "principalId", "value": event.PrincipalID()},
		{"key": "aggregateType", "value": usecase.ExtractAggregateType(event.Subject())},
	})
	if err != nil {
		return fmt.Errorf("marshal context: %w", err)
	}

	dedupID := event.EventType() + "-" + event.EventID()
	var audience any
	if a, ok := event.(addressed); ok {
		audience = nullIfEmpty(a.AudienceApplicationCode())
	}
	var clientID any
	if c, ok := event.(clientScoped); ok {
		clientID = nullIfEmpty(c.EventClientID())
	}

	now := time.Now().UTC()
	if s.payloads.TableWrites() {
		err = s.writeNewShape(ctx, tx, event, data, contextData, dedupID, clientID, audience, now)
	} else {
		// No ON CONFLICT here — msg_events is partitioned by created_at and
		// the dedup unique index is composite (deduplication_id, created_at),
		// which Postgres can't infer from a column list. Plain INSERT:
		// dedup duplicate errors bubble up as TX failures.
		_, err = tx.Exec(ctx,
			`INSERT INTO msg_events
			     (id, spec_version, type, source, subject,
			      time, data, correlation_id, causation_id,
			      deduplication_id, message_group, client_id,
			      context_data, created_at, audience_application_code)
			 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $11, $12, $13::jsonb, $14, $15)`,
			event.EventID(), event.SpecVersion(), event.EventType(),
			event.Source(), event.Subject(),
			eventTime(event), data, nullIfEmpty(event.CorrelationID()), nullIfEmpty(event.CausationID()),
			dedupID, nullIfEmpty(event.MessageGroup()), clientID,
			contextData, now, audience,
		)
	}
	if err != nil {
		slog.Error("msg_events insert failed", "event_type", event.EventType(), "err", err)
		return fmt.Errorf("insert msg_events: %w", err)
	}
	if affectsRouterConfig(event.EventType()) {
		if fn := routerConfigHook.Load(); fn != nil {
			(*fn)()
		}
	}
	return nil
}

// writeNewShape inserts the event with payload_id and its payload row, both
// under createdAt, in one statement on the use case's transaction.
func (s *Sink) writeNewShape(ctx context.Context, tx pgx.Tx, event usecase.DomainEvent,
	data, contextData []byte, dedupID string, clientID, audience any, createdAt time.Time,
) error {
	p := s.payloads.PrepareInline([]payloadstore.Item{{CreatedAt: createdAt, Data: data}})[0]
	if p.Err != nil {
		return fmt.Errorf("event %s data: %w", event.EventID(), p.Err)
	}
	args := append([]any{
		event.EventID(), event.SpecVersion(), event.EventType(),
		event.Source(), event.Subject(),
		eventTime(event), nullIfEmpty(event.CorrelationID()), nullIfEmpty(event.CausationID()),
		dedupID, nullIfEmpty(event.MessageGroup()), clientID,
		contextData, createdAt,
	}, p.Row.InsertArgs()...)
	args = append(args, audience)
	_, err := tx.Exec(ctx,
		`WITH p AS (
		     INSERT INTO msg_payloads (id, created_at, data, ref, size)
		     VALUES ($14, $15, $16, $17, $18)
		 )
		 INSERT INTO msg_events
		     (id, spec_version, type, source, subject,
		      time, correlation_id, causation_id,
		      deduplication_id, message_group, client_id,
		      context_data, created_at, payload_id, audience_application_code)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb, $13, $14, $19)`,
		args...)
	return err
}

// nullIfEmpty returns nil for empty strings so optional VARCHAR columns
// store SQL NULL instead of empty-string sentinels.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// WriteAudit inserts an audit log row into aud_logs. Column set
// matches the schema (migrations 006 + 009): id, entity_type, entity_id,
// operation, operation_json, principal_id, application_id, client_id,
// performed_at.
func (*Sink) WriteAudit(ctx context.Context, tx *usecasepgx.DbTx, event usecase.DomainEvent, command any) error {
	// Passwords and secrets never reach aud_logs (the same rule as the Java
	// platform and the SDKs: usecase.RedactAuditJSON).
	cmdJSON, err := usecase.RedactedAuditCommand(command)
	if err != nil {
		return fmt.Errorf("marshal command: %w", err)
	}

	cmdName := "Unknown"
	if command != nil {
		t := reflect.TypeOf(command)
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Name() != "" {
			cmdName = t.Name()
		}
	}

	_, err = tx.Inner().Exec(ctx,
		`INSERT INTO aud_logs
		     (id, entity_type, entity_id, operation,
		      operation_json, principal_id, application_id,
		      client_id, performed_at)
		 VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8, $9)`,
		newAuditID(),
		usecase.ExtractAggregateType(event.Subject()),
		usecase.ExtractEntityID(event.Subject()),
		cmdName,
		cmdJSON,
		nullIfEmpty(event.PrincipalID()),
		nil, // application_id
		nil, // client_id
		eventTime(event),
	)
	if err != nil {
		slog.Error("aud_logs insert failed", "event_type", event.EventType(), "err", err)
		return fmt.Errorf("insert aud_logs: %w", err)
	}
	return nil
}

func eventTime(e usecase.DomainEvent) time.Time {
	t := e.Time()
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t.UTC()
}

// newAuditID generates a 17-char TSID for the audit row, matching the
// aud_logs.id VARCHAR(17) PRIMARY KEY constraint. AuditLog's TSID prefix
// is "aud" → "aud_<13>".
func newAuditID() string {
	return tsid.Generate(tsid.AuditLog)
}
