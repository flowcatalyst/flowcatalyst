package operations

import (
	"context"
	"log/slog"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Closer is the statement close job (docs/metering-spec.md section 6): every Config.CloseInterval
// it closes each period whose close instant (the first of the next month plus the grace) has
// passed, then writes the statement of every client with usage or an adjustment in a closed
// period that has none, one transaction and one event per client. It runs on the stream
// processor's leader; a pass on two processes at once writes each statement once (the unique
// key refuses the second).
type Closer struct {
	Statements *usage.Statements
	Clients    *client.Repository
	UoW        *usecasepgx.UnitOfWork
	Config     usage.Config
	// IsLeader gates a pass; nil is always the leader.
	IsLeader func() bool
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (c *Closer) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// Run passes at once, then every interval, until ctx ends.
func (c *Closer) Run(ctx context.Context) {
	cfg := c.Config.WithDefaults()
	c.pass(ctx)
	tick := time.NewTicker(cfg.CloseInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			c.pass(ctx)
		}
	}
}

func (c *Closer) pass(ctx context.Context) {
	if c.IsLeader != nil && !c.IsLeader() {
		return
	}
	if _, err := c.Pass(ctx); err != nil {
		slog.WarnContext(ctx, "usage close job: pass failed", "err", err)
	}
}

// Pass runs one pass and returns how many statements it wrote.
func (c *Closer) Pass(ctx context.Context) (int, error) {
	cfg := c.Config.WithDefaults()
	now := c.now()
	// Close every period from the oldest the ledger holds to the latest closable one.
	latest := usage.ClosablePeriod(now, cfg.GraceDays)
	for p := usage.MonthStart(cfg.OldestAccepted(now)); !p.After(latest); p = p.AddDate(0, 1, 0) {
		closed, err := c.Statements.IsClosed(ctx, p)
		if err != nil {
			return 0, err
		}
		if !closed {
			if err := c.Statements.MarkClosed(ctx, p, now); err != nil {
				return 0, err
			}
			slog.InfoContext(ctx, "usage close job: period closed", "period", usage.Period(p))
		}
	}
	periods, err := c.Statements.Incomplete(ctx)
	if err != nil {
		return 0, err
	}
	op := CloseStatement(c.Statements, c.Clients, c.now)
	written := 0
	for _, p := range periods {
		clients, err := c.Statements.ClientsToClose(ctx, p)
		if err != nil {
			return written, err
		}
		failed := false
		for _, clientID := range clients {
			_, err := usecaseop.Run(ctx, c.UoW, op, CloseStatementCommand{ClientID: clientID, Period: p}, usecase.NewExecutionContext(""))
			if err != nil {
				failed = true
				slog.WarnContext(ctx, "usage close job: statement not written", "period", usage.Period(p), "client", clientID, "err", err)
				continue
			}
			written++
		}
		if !failed {
			if err := c.Statements.MarkComplete(ctx, p); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}
