package mail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// newMetadata is the metadata of an event the sender writes: no principal, the message's
// correlation id.
func newMetadata(eventType, subject, correlationID string, now time.Time) usecase.EventMetadata {
	return usecase.EventMetadata{
		EventID: tsid.GenerateUntyped(), SpecVersion: "1.0", Source: SourceConst, Type: eventType,
		Subject: subject, OccurredAt: now, CorrelationID: correlationID,
	}
}

// send hands a job's copy to the providers, in the configured order, that have the sender's domain
// verified; the first that sends wins (section 6.6). The outcome is written in its own
// transaction.
func (s *Sender) send(ctx context.Context, j *job) error {
	var sent *provider.Sent
	var sentBy string
	var refused, lastErr error
	for _, p := range s.Providers {
		if !j.from.VerifiedWith(p.Name()) {
			continue
		}
		start := time.Now()
		res, err := p.Send(ctx, j.message)
		providerSeconds.WithLabelValues(p.Name()).Observe(time.Since(start).Seconds())
		if err == nil {
			providerSends.WithLabelValues(p.Name(), "sent").Inc()
			sent, sentBy = &res, p.Name()
			break
		}
		kind := provider.KindOf(err)
		providerSends.WithLabelValues(p.Name(), kind.String()).Inc()
		if kind == provider.Refused {
			refused, sentBy = err, p.Name()
			break
		}
		lastErr = err
		s.log().Warn("mail provider failed; trying the next", "provider", p.Name(), "delivery_id", j.id, "kind", kind.String(), "code", errCode(err))
	}
	return pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := dbq.New(tx)
		d, err := q.MailDeliveryForUpdate(ctx, dbq.MailDeliveryForUpdateParams{ID: j.id, CreatedAt: j.createdAt})
		if err != nil {
			return fmt.Errorf("lock delivery: %w", err)
		}
		if d.Status != "SENDING" {
			return nil // the lease ran out and another pass took it
		}
		msg, err := q.MailMessageGet(ctx, dbq.MailMessageGetParams{ID: d.MessageID, CreatedAt: d.CreatedAt})
		if err != nil {
			return fmt.Errorf("message: %w", err)
		}
		now := s.now()
		switch {
		case j.sandboxed:
			return s.drop(ctx, tx, &d, &msg, ReasonSandboxed, now)
		case sent != nil:
			var pmid *string
			if sent.ProviderMessageID != "" {
				pmid = &sent.ProviderMessageID
			}
			if err := q.MailDeliverySent(ctx, dbq.MailDeliverySentParams{Provider: sentBy, ProviderMessageID: pmid, Now: now, ID: d.ID, CreatedAt: d.CreatedAt}); err != nil {
				return fmt.Errorf("sent: %w", err)
			}
			return s.outcome(ctx, tx, &d, &msg, DeliverySentType, false, "", now)
		case refused != nil:
			return s.bounce(ctx, tx, &d, &msg, sentBy, true, now, now)
		default:
			why := "NO_PROVIDER"
			if lastErr != nil {
				why = "SEND_FAILED " + errCode(lastErr)
			}
			next := now.Add(Backoff(j.attempts))
			return q.MailDeliveryRetry(ctx, dbq.MailDeliveryRetryParams{NextAttemptAt: next, LastError: &why, Now: now, ID: d.ID, CreatedAt: d.CreatedAt})
		}
	})
}

// bounce ends a delivery BOUNCED, adds a permanent bounce's address to the client's suppression
// list and writes the outcome.
func (s *Sender) bounce(ctx context.Context, tx pgx.Tx, d *dbq.MailDelivery, msg *dbq.MailMessage, prov string, permanent bool, at, now time.Time) error {
	q := dbq.New(tx)
	var p *string
	if prov != "" {
		p = &prov
	}
	if err := q.MailDeliveryBounced(ctx, dbq.MailDeliveryBouncedParams{At: at, Permanent: permanent, Provider: p, Now: now, ID: d.ID, CreatedAt: d.CreatedAt}); err != nil {
		return fmt.Errorf("bounced: %w", err)
	}
	if permanent {
		if err := s.suppress(ctx, q, d, "BOUNCE", p, now); err != nil {
			return err
		}
	}
	return s.outcome(ctx, tx, d, msg, DeliveryBouncedType, permanent, "", now)
}

func (s *Sender) suppress(ctx context.Context, q *dbq.Queries, d *dbq.MailDelivery, reason string, prov *string, now time.Time) error {
	clientKey := deref(d.ClientID)
	if err := q.MailSuppressionAdd(ctx, dbq.MailSuppressionAddParams{
		ID: tsid.Generate(tsid.MailSuppression), ClientKey: clientKey, AddressLower: d.RecipientLower,
		Reason: reason, Provider: prov, DeliveryID: &d.ID, CreatedAt: now,
	}); err != nil {
		return fmt.Errorf("suppress: %w", err)
	}
	return nil
}

// Callback results, for fc_mail_callbacks_total.
const (
	CallbackApplied = "applied"
	CallbackIgnored = "ignored"
	CallbackUnknown = "unknown"
)

// ApplyCallback records one provider callback (section 8.3): the delivery's state and instant, a
// hard bounce or a complaint added to the client's suppression list, and the outcome event, in one
// transaction. A state never moves back, and a callback delivered twice writes one outcome. It
// returns the result for the metric.
func (s *Sender) ApplyCallback(ctx context.Context, cb provider.Callback) (string, error) {
	q := dbq.New(s.Pool)
	var id string
	var createdAt time.Time
	if cb.DeliveryID != "" {
		d, err := q.MailDeliveryFind(ctx, cb.DeliveryID)
		if err == nil {
			id, createdAt = d.ID, d.CreatedAt
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", fmt.Errorf("find delivery: %w", err)
		}
	}
	if id == "" && cb.ProviderMessageID != "" {
		pmid := cb.ProviderMessageID
		r, err := q.MailDeliveryFindByProviderMessage(ctx, dbq.MailDeliveryFindByProviderMessageParams{
			ProviderMessageID: &pmid, RecipientLower: strings.ToLower(cb.Recipient),
		})
		if err == nil {
			id, createdAt = r.ID, r.CreatedAt
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", fmt.Errorf("find delivery: %w", err)
		}
	}
	if id == "" {
		return CallbackUnknown, nil
	}
	result := CallbackIgnored
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := dbq.New(tx)
		d, err := q.MailDeliveryForUpdate(ctx, dbq.MailDeliveryForUpdateParams{ID: id, CreatedAt: createdAt})
		if err != nil {
			return fmt.Errorf("lock delivery: %w", err)
		}
		msg, err := q.MailMessageGet(ctx, dbq.MailMessageGetParams{ID: d.MessageID, CreatedAt: d.CreatedAt})
		if err != nil {
			return fmt.Errorf("message: %w", err)
		}
		now := s.now()
		at := cb.At
		if at.IsZero() {
			at = now
		}
		after := d.Status == "SENT" || d.Status == "DELIVERED"
		switch {
		case cb.Kind == provider.CallbackDelivered && d.Status == "SENT":
			if err := q.MailDeliveryDelivered(ctx, dbq.MailDeliveryDeliveredParams{At: at, Now: now, ID: d.ID, CreatedAt: d.CreatedAt}); err != nil {
				return fmt.Errorf("delivered: %w", err)
			}
			result = CallbackApplied
			return s.outcome(ctx, tx, &d, &msg, DeliveryDeliveredType, false, "", now)
		case cb.Kind == provider.CallbackBounced && after:
			result = CallbackApplied
			return s.bounce(ctx, tx, &d, &msg, cb.Provider, cb.Permanent, at, now)
		case cb.Kind == provider.CallbackComplained && after:
			if err := q.MailDeliveryComplained(ctx, dbq.MailDeliveryComplainedParams{At: at, Now: now, ID: d.ID, CreatedAt: d.CreatedAt}); err != nil {
				return fmt.Errorf("complained: %w", err)
			}
			p := cb.Provider
			if err := s.suppress(ctx, q, &d, "COMPLAINT", &p, now); err != nil {
				return err
			}
			result = CallbackApplied
			return s.outcome(ctx, tx, &d, &msg, DeliveryComplainedType, false, "", now)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

// errCode is a send error's code, never its text (which may quote an address).
func errCode(err error) string {
	var se *provider.SendError
	if errors.As(err, &se) && se.Code != "" {
		return se.Code
	}
	return "ERROR"
}
