package mail

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// EventWriter writes an event that is not a use case's in the caller's transaction
// (platformsink.Sink.WriteEventTx).
type EventWriter interface {
	WriteEventTx(ctx context.Context, tx pgx.Tx, event usecase.DomainEvent) error
}

// ClientCodes gives a client's identifier by its id, for the outcome events' clientCode.
type ClientCodes interface {
	ClientCode(ctx context.Context, clientID string) (string, error)
}

// Sender decides due deliveries against the controls and hands those that pass to the providers
// (docs/mail-spec.md section 5.1). It runs on the stream processor's leader.
type Sender struct {
	Pool      *pgxpool.Pool
	Providers []provider.Provider
	Ledger    *usage.Ledger
	Events    EventWriter
	Clients   ClientCodes
	Config    Config
	// PlatformApplicationID is the platform application, under which the mail meters count.
	PlatformApplicationID func(ctx context.Context) (string, error)
	// IsLeader gates every pass; nil is always the leader.
	IsLeader func() bool
	// CheckDomains checks the domains not yet verified (the maintenance pass); nil skips it.
	CheckDomains func(ctx context.Context)
	// Wake, when set, receives a value when mail was ingested (pg_notify fc_mail_ingested).
	Wake <-chan struct{}
	Now  func() time.Time
	Log  *slog.Logger
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Sender) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Run passes every Config.SendInterval (or at once when woken) until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	cfg := s.Config.WithDefaults()
	tick := time.NewTicker(cfg.SendInterval)
	defer tick.Stop()
	var maintained time.Time
	for {
		if s.IsLeader == nil || s.IsLeader() {
			if time.Since(maintained) >= MaintenanceInterval {
				maintained = time.Now()
				if err := s.Maintain(ctx); err != nil && ctx.Err() == nil {
					s.log().Warn("mail maintenance pass failed", "err", err)
				}
			}
			if err := s.releaseLeases(ctx); err != nil && ctx.Err() == nil {
				s.log().Warn("mail sender: leases not released", "err", err)
			}
			if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
				s.log().Warn("mail sender pass failed", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.Wake:
		}
	}
}

// job is a delivery that passed the controls: the copy to send.
type job struct {
	id        string
	createdAt time.Time
	message   provider.Message
	from      *From
	// sandboxed: the copy goes to the catch-all, and the delivery ends DROPPED SANDBOXED whatever
	// the provider says.
	sandboxed bool
	attempts  int32
}

// passState memoises what one pass reads more than once.
type passState struct {
	types    map[string]*mailtype.Type
	settings map[string]*dbq.MailAppSetting
}

// Pass decides up to Config.SendBatch due deliveries, one transaction each, then sends the copies
// that passed, concurrently. It returns the first database error; a delivery's own failure is
// recorded on it.
func (s *Sender) Pass(ctx context.Context) error {
	cfg := s.Config.WithDefaults()
	q := dbq.New(s.Pool)
	now := s.now()
	if n, err := q.MailDeliveriesDueCount(ctx, now); err == nil {
		dueGauge.Set(float64(n))
	}
	due, err := q.MailDeliveriesDue(ctx, dbq.MailDeliveriesDueParams{Now: now, Batch: int32(cfg.SendBatch)}) //nolint:gosec // a bounded setting
	if err != nil {
		return fmt.Errorf("due deliveries: %w", err)
	}
	ps := &passState{types: map[string]*mailtype.Type{}, settings: map[string]*dbq.MailAppSetting{}}
	var jobs []*job
	for _, d := range due {
		var j *job
		err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			var err error
			j, err = s.decide(ctx, tx, ps, d.ID, d.CreatedAt)
			return err
		})
		if err != nil {
			return fmt.Errorf("decide delivery %s: %w", d.ID, err)
		}
		if j != nil {
			jobs = append(jobs, j)
		}
	}
	sem := make(chan struct{}, cfg.SendConcurrency)
	var wg sync.WaitGroup
	for _, j := range jobs {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			defer func() {
				if r := recover(); r != nil {
					s.log().Error("mail send panicked", "delivery_id", j.id, "panic", fmt.Sprint(r))
				}
			}()
			if err := s.send(ctx, j); err != nil && ctx.Err() == nil {
				s.log().Warn("mail send outcome not recorded; the lease will make it due again", "delivery_id", j.id, "err", err)
			}
		}()
	}
	wg.Wait()
	return nil
}

// Backoff is the wait before a delivery is tried again after its attempt-th failed send: 30 seconds
// doubled per attempt, at most 30 minutes.
func Backoff(attempt int32) time.Duration {
	d := 30 * time.Second
	for i := int32(1); i < attempt && d < 30*time.Minute; i++ {
		d *= 2
	}
	return min(d, 30*time.Minute)
}
