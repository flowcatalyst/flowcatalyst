package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// The drop reasons (the framework contract's section 9).
const (
	ReasonRepeat           = "REPEAT"
	ReasonSuppressed       = "SUPPRESSED"
	ReasonRecipientLimited = "RECIPIENT_LIMITED"
	ReasonLimited          = "LIMITED"
	ReasonSandboxed        = "SANDBOXED"
	ReasonExpired          = "EXPIRED"
)

// decide applies the controls to one due delivery, in tx, under its client's lock
// (docs/mail-spec.md section 5.1). It returns the copy to send when the delivery passed.
func (s *Sender) decide(ctx context.Context, tx pgx.Tx, ps *passState, id string, createdAt time.Time) (*job, error) {
	cfg := s.Config.WithDefaults()
	q := dbq.New(tx)
	d, err := q.MailDeliveryForUpdate(ctx, dbq.MailDeliveryForUpdateParams{ID: id, CreatedAt: createdAt})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock delivery: %w", err)
	}
	lockKey := "app:" + d.ApplicationID
	if d.ClientID != nil {
		lockKey = *d.ClientID
	}
	if err := q.MailClientLock(ctx, lockKey); err != nil {
		return nil, fmt.Errorf("client lock: %w", err)
	}
	now := s.now()
	if (d.Status != "PENDING" && d.Status != "HELD") || d.NextAttemptAt == nil || d.NextAttemptAt.After(now) {
		return nil, nil // decided meanwhile
	}
	msg, err := q.MailMessageGet(ctx, dbq.MailMessageGetParams{ID: d.MessageID, CreatedAt: d.CreatedAt})
	if err != nil {
		return nil, fmt.Errorf("message: %w", err)
	}
	ty, err := s.mailType(ctx, q, ps, d.TypeID)
	if err != nil {
		return nil, err
	}
	drop := func(reason string) (*job, error) {
		return nil, s.drop(ctx, tx, &d, &msg, reason, now)
	}
	hold := func(until time.Time, why string) (*job, error) {
		return nil, q.MailDeliveryHold(ctx, dbq.MailDeliveryHoldParams{
			NextAttemptAt: until, LastError: &why, Now: now, ID: d.ID, CreatedAt: d.CreatedAt,
		})
	}

	if !now.Before(d.ExpiresAt) {
		return drop(ReasonExpired)
	}
	// 1. Paused.
	if _, err := q.MailPaused(ctx, dbq.MailPausedParams{ApplicationID: d.ApplicationID, ClientID: d.ClientID, TypeID: d.TypeID}); err == nil {
		return hold(now.Add(PausedRecheck), "PAUSED")
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("pauses: %w", err)
	}
	// 3. Repeat protection (an earlier copy of this delivery itself was never counted).
	if w := ty.RepeatWindow(); w > 0 && d.CountedAt == nil {
		since := now.Add(-w)
		seen, err := q.MailRepeatSeen(ctx, dbq.MailRepeatSeenParams{Fingerprint: d.Fingerprint, Since: since})
		if err != nil {
			return nil, fmt.Errorf("repeat: %w", err)
		}
		if seen {
			return drop(ReasonRepeat)
		}
	}
	// 4. The suppression list.
	clientKey := ""
	if d.ClientID != nil {
		clientKey = *d.ClientID
	}
	suppressed, err := q.MailSuppressed(ctx, dbq.MailSuppressedParams{ClientKey: clientKey, AddressLower: d.RecipientLower})
	if err != nil {
		return nil, fmt.Errorf("suppressions: %w", err)
	}
	if suppressed {
		return drop(ReasonSuppressed)
	}
	if !ty.Essential && d.CountedAt == nil {
		// 5. The per-recipient cap.
		st, err := s.settings(ctx, q, ps, d.ApplicationID)
		if err != nil {
			return nil, err
		}
		for _, w := range []struct {
			span  time.Duration
			limit int64
		}{{time.Hour, int64(intOr(st.RecipientPerHour, DefaultRecipientPerHour))}, {24 * time.Hour, int64(intOr(st.RecipientPerDay, DefaultRecipientPerDay))}} {
			since := now.Add(-w.span)
			n, err := q.MailRecipientCounted(ctx, dbq.MailRecipientCountedParams{
				ApplicationID: d.ApplicationID, ClientID: d.ClientID, RecipientLower: d.RecipientLower, Since: since,
			})
			if err != nil {
				return nil, fmt.Errorf("recipient cap: %w", err)
			}
			if n+1 > w.limit {
				return drop(ReasonRecipientLimited)
			}
		}
		if d.ClientID != nil {
			// 6. Limits.
			action, until, err := s.overLimit(ctx, q, &d, now)
			if err != nil {
				return nil, err
			}
			switch action {
			case "DROP":
				return drop(ReasonLimited)
			case "HOLD":
				return hold(until, "LIMITED")
			}
			// 7. Surge.
			surged, err := s.surge(ctx, tx, q, &d, &msg, ty, now)
			if err != nil {
				return nil, err
			}
			if surged {
				return hold(now.Add(PausedRecheck), "PAUSED")
			}
		}
	}
	// 8. The sandbox.
	recipient := d.Recipient
	sandboxed := false
	if cfg.NonProduction && !cfg.SandboxAdmits(d.RecipientLower) {
		if cfg.SandboxCatchall == "" {
			return drop(ReasonSandboxed)
		}
		recipient, sandboxed = cfg.SandboxCatchall, true
	}
	// The sender: one that does not resolve waits (decision 10).
	code := DefaultSender
	if msg.SenderCode != nil {
		code = *msg.SenderCode
	}
	from, err := ResolveSender(ctx, q, d.ApplicationID, msg.ApplicationCode, d.ClientID, code, cfg.PlatformDomain)
	if err != nil {
		return nil, err
	}
	if from == nil {
		next := now.Add(Backoff(d.Attempts + 1))
		why := "SENDER_UNVERIFIED"
		return nil, q.MailDeliveryRetry(ctx, dbq.MailDeliveryRetryParams{NextAttemptAt: next, LastError: &why, Now: now, ID: d.ID, CreatedAt: d.CreatedAt})
	}
	if msg.TextBody == nil && msg.HtmlBody == nil {
		return drop(ReasonExpired) // bodies removed: nothing left to send
	}
	// Counted once, when first handed to a provider (decision 8).
	if d.CountedAt == nil && d.ClientID != nil && !sandboxed {
		platformApp, err := s.PlatformApplicationID(ctx)
		if err != nil {
			return nil, fmt.Errorf("platform application: %w", err)
		}
		if _, err := s.Ledger.Record(ctx, tx, now, []usage.Entry{{
			ID: d.ID, ApplicationID: platformApp, ClientID: *d.ClientID, MeterID: ty.MeterID, Quantity: 1,
			OccurredAt: now, CorrelationID: msg.CorrelationID, Reference: msg.ID, RecordedBy: msg.ReceivedBy,
		}}); err != nil {
			return nil, fmt.Errorf("count delivery: %w", err)
		}
	}
	lease := now.Add(SendLease)
	if err := q.MailDeliverySending(ctx, dbq.MailDeliverySendingParams{Now: now, LeaseUntil: lease, ID: d.ID, CreatedAt: d.CreatedAt}); err != nil {
		return nil, fmt.Errorf("sending: %w", err)
	}
	to, cc := headerLists(msg.Headers)
	replyTo := ""
	if msg.ReplyTo != nil {
		replyTo = *msg.ReplyTo
	}
	return &job{
		id: d.ID, createdAt: d.CreatedAt, from: from, sandboxed: sandboxed, attempts: d.Attempts + 1,
		message: provider.Message{
			DeliveryID: d.ID, MessageID: msg.ID,
			From:    provider.Address{Address: from.Address, Name: from.Name},
			ReplyTo: replyTo, To: to, Cc: cc, Recipient: recipient,
			Subject: msg.Subject, Text: deref(msg.TextBody), HTML: deref(msg.HtmlBody),
			Date:            now,
			MessageIDHeader: "<" + d.ID + "." + msg.ID + "@" + from.Domain + ">",
		},
	}, nil
}

// overLimit reports the action of the first limit the delivery would exceed ("" for none) and,
// for HOLD, the instant the exceeded window that ends last allows it (section 5.2).
func (s *Sender) overLimit(ctx context.Context, q *dbq.Queries, d *dbq.MailDelivery, now time.Time) (string, time.Time, error) {
	rows, err := q.MailLimitsFor(ctx, dbq.MailLimitsForParams{
		ClientID: *d.ClientID, ApplicationID: d.ApplicationID, Subdomain: d.Subdomain, TypeID: d.TypeID,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("limits: %w", err)
	}
	// Per level, the client's own row over the every-client row.
	chosen := map[string]dbq.MailLimitsForRow{}
	for _, r := range rows {
		if cur, ok := chosen[r.Level]; !ok || (cur.ClientID == nil && r.ClientID != nil) {
			chosen[r.Level] = r
		}
	}
	hour := now.Truncate(time.Hour)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	windows := []struct {
		kind       string
		start, end time.Time
		limit      func(dbq.MailLimitsForRow) *int64
	}{
		{"HOUR", hour, hour.Add(time.Hour), func(r dbq.MailLimitsForRow) *int64 { return r.PerHour }},
		{"DAY", day, day.AddDate(0, 0, 1), func(r dbq.MailLimitsForRow) *int64 { return r.PerDay }},
		{"MONTH", month, month.AddDate(0, 1, 0), func(r dbq.MailLimitsForRow) *int64 { return r.PerMonth }},
	}
	action, until := "", time.Time{}
	for _, level := range []string{"CLIENT", "APPLICATION", "SUBDOMAIN", "TYPE"} {
		r, ok := chosen[level]
		if !ok {
			continue
		}
		for _, w := range windows {
			lim := w.limit(r)
			if lim == nil {
				continue
			}
			n, err := q.MailCounted(ctx, dbq.MailCountedParams{
				ClientID: *d.ClientID, WindowKind: w.kind, WindowStart: w.start, Level: level,
				ApplicationID: d.ApplicationID, Subdomain: d.Subdomain, TypeID: d.TypeID,
			})
			if err != nil {
				return "", time.Time{}, fmt.Errorf("limit count: %w", err)
			}
			if n+1 <= *lim {
				continue
			}
			if r.Action == "DROP" {
				return "DROP", time.Time{}, nil
			}
			action = "HOLD"
			if w.end.After(until) {
				until = w.end
			}
		}
	}
	return action, until, nil
}

// surge pauses the type for the delivery's client when its deliveries counted in the last five
// minutes exceed both FC_MAIL_SURGE_MIN and FC_MAIL_SURGE_FACTOR times its average per five
// minutes over the 24 hours before (section 5.5). It reports whether the type is now paused.
func (s *Sender) surge(ctx context.Context, tx pgx.Tx, q *dbq.Queries, d *dbq.MailDelivery, msg *dbq.MailMessage, ty *mailtype.Type, now time.Time) (bool, error) {
	cfg := s.Config.WithDefaults()
	from := now.Add(-SurgeWindow)
	recent, err := q.MailTypeCounted(ctx, dbq.MailTypeCountedParams{TypeID: d.TypeID, ClientID: d.ClientID, FromAt: from, UntilAt: now})
	if err != nil {
		return false, fmt.Errorf("surge count: %w", err)
	}
	recent++
	if recent <= cfg.SurgeMin {
		return false, nil
	}
	dayFrom := from.Add(-24 * time.Hour)
	base, err := q.MailTypeCounted(ctx, dbq.MailTypeCountedParams{TypeID: d.TypeID, ClientID: d.ClientID, FromAt: dayFrom, UntilAt: from})
	if err != nil {
		return false, fmt.Errorf("surge baseline: %w", err)
	}
	// recent > factor * base / 288 (the number of five-minute windows in a day)
	if recent*288 <= cfg.SurgeFactor*base {
		return false, nil
	}
	pauseID := tsid.Generate(tsid.MailPause)
	n, err := q.MailPauseInsert(ctx, dbq.MailPauseInsertParams{
		ID: pauseID, ApplicationID: d.ApplicationID, ClientID: d.ClientID, TypeID: &d.TypeID, Reason: "SURGE", CreatedAt: now,
	})
	if err != nil {
		return false, fmt.Errorf("surge pause: %w", err)
	}
	if n == 0 {
		return true, nil // already paused for the client
	}
	surgePauses.WithLabelValues(msg.ApplicationCode).Inc()
	s.log().Warn("mail type paused for a surge", "type", ty.Code, "client_id", *d.ClientID, "recent", recent, "baseline_day", base)
	code, err := s.clientCode(ctx, d.ClientID)
	if err != nil {
		return false, err
	}
	ev := TypePauseEvent{
		Metadata: newMetadata(TypePausedType, "platform.mail.pause."+pauseID, msg.CorrelationID, now),
		PauseID:  pauseID, TypeCode: ty.Code, ApplicationCode: msg.ApplicationCode, ClientID: *d.ClientID, ClientCode: code,
	}
	if err := s.Events.WriteEventTx(ctx, tx, ev); err != nil {
		return false, fmt.Errorf("surge event: %w", err)
	}
	return true, nil
}

// drop ends a delivery DROPPED with the reason and writes its outcome event.
func (s *Sender) drop(ctx context.Context, tx pgx.Tx, d *dbq.MailDelivery, msg *dbq.MailMessage, reason string, now time.Time) error {
	if err := dbq.New(tx).MailDeliveryDrop(ctx, dbq.MailDeliveryDropParams{Reason: reason, Now: now, ID: d.ID, CreatedAt: d.CreatedAt}); err != nil {
		return fmt.Errorf("drop: %w", err)
	}
	return s.outcome(ctx, tx, d, msg, DeliveryDroppedType, false, reason, now)
}

// outcome writes a delivery's outcome event, addressed to the application, for the mail's client.
func (s *Sender) outcome(ctx context.Context, tx pgx.Tx, d *dbq.MailDelivery, msg *dbq.MailMessage, eventType string, permanent bool, reason string, now time.Time) error {
	code, err := s.clientCode(ctx, d.ClientID)
	if err != nil {
		return err
	}
	ev := DeliveryEvent{
		Metadata:   newMetadata(eventType, "platform.mail.delivery."+d.ID, msg.CorrelationID, now),
		DeliveryID: d.ID, MessageID: msg.ID, TypeCode: msg.TypeCode, Reference: deref(msg.Reference),
		ApplicationCode: msg.ApplicationCode, ClientID: deref(d.ClientID), ClientCode: code,
		Recipient: d.Recipient, Permanent: permanent, Reason: reason,
	}
	if err := s.Events.WriteEventTx(ctx, tx, ev); err != nil {
		return fmt.Errorf("outcome event: %w", err)
	}
	outcome := eventType[len("platform:mail:delivery:"):]
	if reason != "" {
		outcome += "_" + reason
	}
	deliveriesTotal.WithLabelValues(msg.ApplicationCode, outcome).Inc()
	return nil
}

func (s *Sender) clientCode(ctx context.Context, clientID *string) (string, error) {
	if clientID == nil || s.Clients == nil {
		return "", nil
	}
	code, err := s.Clients.ClientCode(ctx, *clientID)
	if err != nil {
		return "", fmt.Errorf("client code: %w", err)
	}
	return code, nil
}

func (s *Sender) mailType(ctx context.Context, q *dbq.Queries, ps *passState, id string) (*mailtype.Type, error) {
	if t, ok := ps.types[id]; ok {
		return t, nil
	}
	row, err := q.MailTypeFindByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("mail type %s: %w", id, err)
	}
	t := mailtype.FromRow(row)
	ps.types[id] = t
	return t, nil
}

func (s *Sender) settings(ctx context.Context, q *dbq.Queries, ps *passState, appID string) (*dbq.MailAppSetting, error) {
	if st, ok := ps.settings[appID]; ok {
		return st, nil
	}
	st, err := q.MailAppSettingsFind(ctx, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		st = dbq.MailAppSetting{ApplicationID: appID}
	} else if err != nil {
		return nil, fmt.Errorf("mail settings: %w", err)
	}
	ps.settings[appID] = &st
	return &st, nil
}

// headerLists decodes a message's headers column: the to and cc lists as written.
func headerLists(raw json.RawMessage) (to, cc []provider.Address) {
	var h struct {
		To []struct{ Address, Name string } `json:"to"`
		Cc []struct{ Address, Name string } `json:"cc"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &h) != nil {
		return nil, nil
	}
	for _, a := range h.To {
		to = append(to, provider.Address{Address: a.Address, Name: a.Name})
	}
	for _, a := range h.Cc {
		cc = append(cc, provider.Address{Address: a.Address, Name: a.Name})
	}
	return to, cc
}

func intOr(p *int32, def int32) int32 {
	if p == nil {
		return def
	}
	return *p
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
