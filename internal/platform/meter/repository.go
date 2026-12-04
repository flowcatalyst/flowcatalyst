package meter

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed meter repository.
type Repository struct {
	q *dbq.Queries
}

// NewRepository wires a repository against a pgx pool.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{q: dbq.New(pool)}
}

// FindByCode loads a meter by its code; nil when there is none.
func (r *Repository) FindByCode(ctx context.Context, code string) (*Meter, error) {
	res, err := r.q.UsageMeterFindByCode(ctx, code)
	row, err := repocommon.One(res, err, "usage_meters FindByCode")
	if row == nil || err != nil {
		return nil, err
	}
	return fromRow(*row), nil
}

// FindByID loads a meter by its id; nil when there is none.
func (r *Repository) FindByID(ctx context.Context, id string) (*Meter, error) {
	res, err := r.q.UsageMeterFindByID(ctx, id)
	row, err := repocommon.One(res, err, "usage_meters FindByID")
	if row == nil || err != nil {
		return nil, err
	}
	return fromRow(*row), nil
}

// FindByApplication lists an application's meters, retired ones included, by code.
func (r *Repository) FindByApplication(ctx context.Context, applicationID string) ([]Meter, error) {
	rows, err := r.q.UsageMeterFindByApplication(ctx, applicationID)
	if err != nil {
		return nil, fmt.Errorf("usage_meters FindByApplication: %w", err)
	}
	return fromRows(rows), nil
}

// List lists every meter, or those of one application code when applicationCode is not nil.
func (r *Repository) List(ctx context.Context, applicationCode *string) ([]Meter, error) {
	rows, err := r.q.UsageMeterList(ctx, applicationCode)
	if err != nil {
		return nil, fmt.Errorf("usage_meters List: %w", err)
	}
	return fromRows(rows), nil
}

// Persist implements usecasepgx.Persist[Meter]: an upsert by id in the use case's transaction.
// The code, the application and the unit are written once, at creation.
func (r *Repository) Persist(ctx context.Context, m *Meter, tx *usecasepgx.DbTx) error {
	err := r.q.WithTx(tx.Inner()).UsageMeterUpsert(ctx, dbq.UsageMeterUpsertParams{
		ID: m.ID, Code: m.Code, ApplicationID: m.ApplicationID, ApplicationCode: m.ApplicationCode,
		Subdomain: m.Subdomain, Aggregate: m.Aggregate, MeterName: m.MeterName, Name: m.Name,
		Description: m.Description, Unit: m.Unit, Retired: m.Retired, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("usage_meters persist: %w", err)
	}
	return nil
}

func fromRows(rows []dbq.UsageMeter) []Meter {
	out := make([]Meter, 0, len(rows))
	for _, row := range rows {
		out = append(out, *fromRow(row))
	}
	return out
}

func fromRow(row dbq.UsageMeter) *Meter {
	return &Meter{
		ID: row.ID, Code: row.Code, ApplicationID: row.ApplicationID, ApplicationCode: row.ApplicationCode,
		Subdomain: row.Subdomain, Aggregate: row.Aggregate, MeterName: row.MeterName, Name: row.Name,
		Description: row.Description, Unit: row.Unit, Retired: row.Retired, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

// Delete implements usecasepgx.Persist[Meter]. A meter is never deleted (entries, counters,
// quotas and closed statements name it); the sync retires it instead.
func (r *Repository) Delete(context.Context, *Meter, *usecasepgx.DbTx) error {
	return fmt.Errorf("usage_meters: a meter is never deleted, it is retired")
}
