package mail

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ChannelIngested is NOTIFYed by the ingest transaction; the sender wakes at once.
const ChannelIngested = "fc_mail_ingested"

// ListenIngested LISTENs on ChannelIngested on a connection of its own and signals wake (without
// blocking) on each notification, reconnecting after a failure, until ctx ends. The sender's
// interval is the fallback.
func ListenIngested(ctx context.Context, pool *pgxpool.Pool, wake chan<- struct{}) {
	pause := time.Second
	for ctx.Err() == nil {
		err := listenOnce(ctx, pool, wake)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("mail sender: listener lost; reconnecting", "err", err, "in", pause)
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		pause = min(pause*2, 30*time.Second)
	}
}

func listenOnce(ctx context.Context, pool *pgxpool.Pool, wake chan<- struct{}) error {
	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+ChannelIngested); err != nil {
		return err
	}
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
