package dispatchjobdescriptor

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed repository. Table:
// msg_dispatch_job_descriptors.
type Repository struct {
	q *dbq.Queries
}

// NewRepository wires a repo.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{q: dbq.New(pool)}
}

// FindByID loads by id (nil when absent).
func (r *Repository) FindByID(ctx context.Context, id string) (*DispatchJobDescriptor, error) {
	res, err := r.q.DispatchJobDescriptorFindByID(ctx, id)
	row, err := repocommon.One(res, err, "dispatch_job_descriptor repo")
	if row == nil || err != nil {
		return nil, err
	}
	return fromRow(*row), nil
}

// FindByCode loads by code (nil when absent).
func (r *Repository) FindByCode(ctx context.Context, code string) (*DispatchJobDescriptor, error) {
	res, err := r.q.DispatchJobDescriptorFindByCode(ctx, code)
	row, err := repocommon.One(res, err, "dispatch_job_descriptor repo")
	if row == nil || err != nil {
		return nil, err
	}
	return fromRow(*row), nil
}

// FindAll lists every descriptor, or (application non-nil) one application's,
// ordered by code.
func (r *Repository) FindAll(ctx context.Context, application *string) ([]DispatchJobDescriptor, error) {
	var (
		rows []dbq.MsgDispatchJobDescriptor
		err  error
	)
	if application != nil {
		rows, err = r.q.DispatchJobDescriptorFindByApplication(ctx, *application)
	} else {
		rows, err = r.q.DispatchJobDescriptorFindAll(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch_job_descriptor repo: %w", err)
	}
	out := make([]DispatchJobDescriptor, 0, len(rows))
	for _, row := range rows {
		out = append(out, *fromRow(row))
	}
	return out, nil
}

// NamesByCodes maps each catalogued code among codes to its name, in one
// read. A code with no descriptor is absent from the map.
func (r *Repository) NamesByCodes(ctx context.Context, codes []string) (map[string]string, error) {
	if len(codes) == 0 {
		return map[string]string{}, nil
	}
	rows, err := r.q.DispatchJobDescriptorNamesByCodes(ctx, codes)
	if err != nil {
		return nil, fmt.Errorf("dispatch_job_descriptor names: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Code] = row.Name
	}
	return out, nil
}

// Persist implements usecasepgx.Persist[DispatchJobDescriptor].
func (r *Repository) Persist(ctx context.Context, d *DispatchJobDescriptor, tx *usecasepgx.DbTx) error {
	return r.q.WithTx(tx.Inner()).DispatchJobDescriptorUpsert(ctx, dbq.DispatchJobDescriptorUpsertParams{
		ID:              d.ID,
		Code:            d.Code,
		ApplicationCode: d.ApplicationCode,
		Name:            d.Name,
		Description:     d.Description,
		CreatedAt:       d.CreatedAt,
		UpdatedAt:       d.UpdatedAt,
	})
}

// Delete removes the row.
func (r *Repository) Delete(ctx context.Context, d *DispatchJobDescriptor, tx *usecasepgx.DbTx) error {
	return r.q.WithTx(tx.Inner()).DispatchJobDescriptorDelete(ctx, d.ID)
}

func fromRow(row dbq.MsgDispatchJobDescriptor) *DispatchJobDescriptor {
	return &DispatchJobDescriptor{
		ID:              row.ID,
		Code:            row.Code,
		ApplicationCode: row.ApplicationCode,
		Name:            row.Name,
		Description:     row.Description,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
	}
}
