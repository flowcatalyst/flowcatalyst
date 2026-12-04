package usage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// MaxQuota bounds a quota's limit in a window (10^15: a thousand of the largest single record).
const MaxQuota int64 = 1_000_000_000_000_000

// Quota is the operator's limit on what one client may use of one meter per UTC hour, day and
// month (docs/metering-spec.md section 5.1). A nil limit is no limit in that window; at least one
// is set.
type Quota struct {
	ID        string
	ClientID  string
	MeterID   string
	PerHour   *int64
	PerDay    *int64
	PerMonth  *int64
	CreatedAt time.Time
	UpdatedAt time.Time
	UpdatedBy *string
}

// IDStr satisfies usecase.HasID.
func (q Quota) IDStr() string { return q.ID }

// NewQuota starts a quota for a client and meter.
func NewQuota(clientID, meterID string, now time.Time) *Quota {
	return &Quota{ID: tsid.Generate(tsid.UsageQuota), ClientID: clientID, MeterID: meterID, CreatedAt: now, UpdatedAt: now}
}

// Limit is the quota's limit in a window kind; nil is none.
func (q *Quota) Limit(kind WindowKind) *int64 {
	if q == nil {
		return nil
	}
	switch kind {
	case WindowHour:
		return q.PerHour
	case WindowDay:
		return q.PerDay
	case WindowMonth:
		return q.PerMonth
	}
	return nil
}

// Outcome is a check's answer.
type Outcome string

// The outcomes the platform gives. Unavailable is the caller's (no answer), never the platform's.
const (
	Allowed  Outcome = "ALLOWED"
	Exceeded Outcome = "EXCEEDED"
)

// Decision is what Check decided, with the window it is about. Window is empty when no window has
// a quota (the answer is then only Allowed).
type Decision struct {
	Outcome      Outcome
	Window       WindowKind
	WindowEndsAt time.Time
	Quota        int64
	Used         int64
	// Remaining is quota - used - quantity in the window, when allowed.
	Remaining int64
}

// Check decides whether quantity more fits the quota at now, given what was used in the windows
// that hold now. A window is exceeded when used + quantity > its limit. Exceeded reports the
// exceeded window that ends last (waiting until then lets the quantity through every window);
// allowed reports the window with the least remaining. Adjustments are not counted: a quota sees
// the counters only.
func Check(q *Quota, used Usage, quantity int64, now time.Time) Decision {
	var exceeded, tightest *Decision
	for _, w := range Windows(now) {
		limit := q.Limit(w.Kind)
		if limit == nil {
			continue
		}
		u := used[w.Kind]
		d := Decision{Window: w.Kind, WindowEndsAt: w.End, Quota: *limit, Used: u}
		if u+quantity > *limit {
			d.Outcome = Exceeded
			if exceeded == nil || !d.WindowEndsAt.Before(exceeded.WindowEndsAt) {
				exceeded = &d
			}
			continue
		}
		d.Outcome, d.Remaining = Allowed, *limit-u-quantity
		if tightest == nil || d.Remaining < tightest.Remaining {
			tightest = &d
		}
	}
	switch {
	case exceeded != nil:
		return *exceeded
	case tightest != nil:
		return *tightest
	}
	return Decision{Outcome: Allowed}
}

// QuotaRow is a quota with its meter and client, as the operator's list shows it.
type QuotaRow struct {
	Quota
	MeterCode, MeterName, MeterUnit string
	ClientIdentifier, ClientName    string
}

// QuotaRepository is the Postgres-backed quota repository.
type QuotaRepository struct{ q *dbq.Queries }

// NewQuotaRepository wires a repository against a pgx pool.
func NewQuotaRepository(pool *pgxpool.Pool) *QuotaRepository {
	return &QuotaRepository{q: dbq.New(pool)}
}

// FindByID loads a quota; nil when there is none.
func (r *QuotaRepository) FindByID(ctx context.Context, id string) (*Quota, error) {
	res, err := r.q.UsageQuotaFindByID(ctx, id)
	row, err := repocommon.One(res, err, "usage_quotas FindByID")
	if row == nil || err != nil {
		return nil, err
	}
	return quotaFromRow(*row), nil
}

// FindByClientAndMeter loads the quota of a client and meter; nil when there is none.
func (r *QuotaRepository) FindByClientAndMeter(ctx context.Context, clientID, meterID string) (*Quota, error) {
	res, err := r.q.UsageQuotaFindByClientAndMeter(ctx, dbq.UsageQuotaFindByClientAndMeterParams{ClientID: clientID, MeterID: meterID})
	row, err := repocommon.One(res, err, "usage_quotas FindByClientAndMeter")
	if row == nil || err != nil {
		return nil, err
	}
	return quotaFromRow(*row), nil
}

// List lists quotas with their meter and client (at most 1000), filtered by client and meter
// when given.
func (r *QuotaRepository) List(ctx context.Context, clientID, meterID *string) ([]QuotaRow, error) {
	rows, err := r.q.UsageQuotaList(ctx, dbq.UsageQuotaListParams{ClientID: clientID, MeterID: meterID})
	if err != nil {
		return nil, fmt.Errorf("usage_quotas List: %w", err)
	}
	out := make([]QuotaRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, QuotaRow{
			ID: row.ID, ClientID: row.ClientID, MeterID: row.MeterID, PerHour: row.PerHour, PerDay: row.PerDay,
			PerMonth: row.PerMonth, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, UpdatedBy: row.UpdatedBy,
			MeterCode: row.MeterCode, MeterName: row.MeterName, MeterUnit: row.MeterUnit,
			ClientIdentifier: row.ClientIdentifier, ClientName: row.ClientName,
		})
	}
	return out, nil
}

// Persist implements usecasepgx.Persist[Quota].
func (r *QuotaRepository) Persist(ctx context.Context, q *Quota, tx *usecasepgx.DbTx) error {
	err := r.q.WithTx(tx.Inner()).UsageQuotaUpsert(ctx, dbq.UsageQuotaUpsertParams{
		ID: q.ID, ClientID: q.ClientID, MeterID: q.MeterID, PerHour: q.PerHour, PerDay: q.PerDay, PerMonth: q.PerMonth,
		CreatedAt: q.CreatedAt, UpdatedAt: q.UpdatedAt, UpdatedBy: q.UpdatedBy,
	})
	if err != nil {
		return fmt.Errorf("usage_quotas persist: %w", err)
	}
	return nil
}

// Delete implements usecasepgx.Persist[Quota].
func (r *QuotaRepository) Delete(ctx context.Context, q *Quota, tx *usecasepgx.DbTx) error {
	if err := r.q.WithTx(tx.Inner()).UsageQuotaDelete(ctx, q.ID); err != nil {
		return fmt.Errorf("usage_quotas delete: %w", err)
	}
	return nil
}

func quotaFromRow(row dbq.UsageQuota) *Quota {
	return &Quota{
		ID: row.ID, ClientID: row.ClientID, MeterID: row.MeterID, PerHour: row.PerHour, PerDay: row.PerDay,
		PerMonth: row.PerMonth, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, UpdatedBy: row.UpdatedBy,
	}
}
