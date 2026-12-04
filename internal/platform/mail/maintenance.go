package mail

import (
	"context"
	"fmt"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// MaintenanceInterval is how often the sender's maintenance pass runs (decision 20).
const MaintenanceInterval = time.Hour

// Maintain is the maintenance pass (docs/mail-spec.md decision 20): it prunes ingest keys older
// than 7 days (batches of 5,000), removes the bodies of messages past FC_MAIL_BODY_RETENTION_DAYS
// whose deliveries are all final (batches of 1,000), and checks the domains not yet verified.
func (s *Sender) Maintain(ctx context.Context) error {
	cfg := s.Config.WithDefaults()
	q := dbq.New(s.Pool)
	now := s.now()
	for {
		n, err := q.MailIngestKeysPrune(ctx, dbq.MailIngestKeysPruneParams{Before: now.Add(-IngestKeyRetention), Batch: 5000})
		if err != nil {
			return fmt.Errorf("prune ingest keys: %w", err)
		}
		if n < 5000 {
			break
		}
	}
	before := now.AddDate(0, 0, -cfg.BodyRetentionDays)
	for {
		n, err := q.MailBodiesRemove(ctx, dbq.MailBodiesRemoveParams{Now: now, Before: before, Batch: 1000})
		if err != nil {
			return fmt.Errorf("remove bodies: %w", err)
		}
		if n < 1000 {
			break
		}
	}
	if s.CheckDomains != nil {
		s.CheckDomains(ctx)
	}
	return nil
}

// releaseLeases makes due again the deliveries whose send lease ran out (decision 7).
func (s *Sender) releaseLeases(ctx context.Context) error {
	if _, err := dbq.New(s.Pool).MailLeasesRelease(ctx, s.now()); err != nil {
		return fmt.Errorf("release leases: %w", err)
	}
	return nil
}
