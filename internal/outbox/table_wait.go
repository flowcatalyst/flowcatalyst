package outbox

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// ProcessorColumns are the outbox_messages columns the processor reads or writes. The SDK-owned
// columns (client_id, payload_size, headers) are not among them: the processor reads around them.
var ProcessorColumns = []string{
	"id", "type", "message_group", "payload", "status", "retry_count",
	"error_message", "created_at", "updated_at",
}

// TableStateFunc reports whether outbox_messages exists and which of [ProcessorColumns] it lacks
// (nil when it does not exist). It runs no DDL.
type TableStateFunc func(ctx context.Context) (exists bool, missing []string, err error)

// WaitOptions paces [WaitForTable]. Zero values take the defaults.
type WaitOptions struct {
	// CheckEvery is how often the table is looked for (default 2s).
	CheckEvery time.Duration
	// LogEvery is how often "still waiting" is logged after the first message (default 1m), so a
	// deployment whose application never creates the table is visible in the log.
	LogEvery time.Duration
	// Checked, when set, is called after every check that reached the database.
	Checked func()
}

// WaitForTable returns once outbox_messages exists with every column in [ProcessorColumns]
// (tableState says),
// checking every opts.CheckEvery and creating nothing. It is the start of a processor that does
// not own the table (the application's migrations create it), which may start before the
// application's first migration has run. It logs once when it starts waiting and again every
// opts.LogEvery while it waits. A check that fails (the database cannot be reached, a wrong
// password, no permission) is returned as an error at once: only a table that is not there yet is
// waited for. It returns ctx.Err() when ctx ends first.
func WaitForTable(ctx context.Context, tableState TableStateFunc, opts WaitOptions) error {
	if opts.CheckEvery <= 0 {
		opts.CheckEvery = 2 * time.Second
	}
	if opts.LogEvery <= 0 {
		opts.LogEvery = time.Minute
	}
	start := time.Now()
	var logged time.Time
	for {
		exists, missing, err := tableState(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("check for outbox_messages: %w", err)
		}
		if opts.Checked != nil {
			opts.Checked()
		}
		if exists && len(missing) == 0 {
			if !logged.IsZero() {
				slog.Info("outbox_messages found; starting the outbox processor",
					"waited", time.Since(start).Round(time.Millisecond).String())
			}
			return nil
		}
		now := time.Now()
		switch {
		case logged.IsZero() && !exists:
			slog.Info("waiting for the application to create outbox_messages; schema creation is off, the application's migrations own the table",
				"check_every", opts.CheckEvery.String(), "log_every", opts.LogEvery.String())
			logged = now
		case logged.IsZero() || now.Sub(logged) >= opts.LogEvery:
			if exists {
				slog.Warn("outbox_messages exists but lacks columns the outbox processor uses; still waiting",
					"missing", missing, "waited", now.Sub(start).Round(time.Second).String())
			} else {
				slog.Warn("still waiting for the application to create outbox_messages",
					"waited", now.Sub(start).Round(time.Second).String())
			}
			logged = now
		}
		t := time.NewTimer(opts.CheckEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
