package oauthresource

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// CodeResourceTaken is the refusal of a sync that lists a URI another application holds.
const CodeResourceTaken = "RESOURCE_TAKEN"

// Repository is the Postgres-backed resource repository.
type Repository struct {
	q *dbq.Queries
}

// NewRepository wires a repository against a pgx pool.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{q: dbq.New(pool)}
}

// FindByURI loads the resource with a canonical URI; nil when there is none.
func (r *Repository) FindByURI(ctx context.Context, uri string) (*Resource, error) {
	res, err := r.q.OAuthResourceFindByURI(ctx, uri)
	row, err := repocommon.One(res, err, "oauth_resources FindByURI")
	if row == nil || err != nil {
		return nil, err
	}
	return fromRow(*row), nil
}

// FindByURIs lists the resources with one of the given canonical URIs, whichever application
// holds them.
func (r *Repository) FindByURIs(ctx context.Context, uris []string) ([]Resource, error) {
	rows, err := r.q.OAuthResourceFindByURIs(ctx, uris)
	if err != nil {
		return nil, fmt.Errorf("oauth_resources FindByURIs: %w", err)
	}
	return fromRows(rows), nil
}

// FindByApplication lists an application's resources by URI.
func (r *Repository) FindByApplication(ctx context.Context, applicationID string) ([]Resource, error) {
	rows, err := r.q.OAuthResourceFindByApplication(ctx, applicationID)
	if err != nil {
		return nil, fmt.Errorf("oauth_resources FindByApplication: %w", err)
	}
	return fromRows(rows), nil
}

// List lists every resource, or those of one application code when applicationCode is not nil.
func (r *Repository) List(ctx context.Context, applicationCode *string) ([]Resource, error) {
	rows, err := r.q.OAuthResourceList(ctx, applicationCode)
	if err != nil {
		return nil, fmt.Errorf("oauth_resources List: %w", err)
	}
	return fromRows(rows), nil
}

// Persist implements usecasepgx.Persist[Resource]: an upsert by id in the use case's
// transaction, or a delete when the sync marked the resource Removed (one rollup event covers
// both, so the sync is one SaveAll plan). The URI and the application are written once, at
// creation. A URI another application took in a concurrent sync is the conflict the sync's own
// check reports (409 RESOURCE_TAKEN), not a server error.
func (r *Repository) Persist(ctx context.Context, res *Resource, tx *usecasepgx.DbTx) error {
	if res.Removed {
		return r.Delete(ctx, res, tx)
	}
	err := r.q.WithTx(tx.Inner()).OAuthResourceUpsert(ctx, dbq.OAuthResourceUpsertParams{
		ID: res.ID, Uri: res.URI, ApplicationID: res.ApplicationID, ApplicationCode: res.ApplicationCode,
		Name: res.Name, CreatedAt: res.CreatedAt, UpdatedAt: res.UpdatedAt,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_oauth_resources_uri" {
		return usecase.Conflict(CodeResourceTaken, "the resource "+res.URI+" is held by another application")
	}
	if err != nil {
		return fmt.Errorf("oauth_resources persist: %w", err)
	}
	return nil
}

// Delete implements usecasepgx.Persist[Resource]: the sync deletes a resource its application
// no longer declares.
func (r *Repository) Delete(ctx context.Context, res *Resource, tx *usecasepgx.DbTx) error {
	if err := r.q.WithTx(tx.Inner()).OAuthResourceDelete(ctx, res.ID); err != nil {
		return fmt.Errorf("oauth_resources delete: %w", err)
	}
	return nil
}

func fromRows(rows []dbq.OauthResource) []Resource {
	out := make([]Resource, 0, len(rows))
	for _, row := range rows {
		out = append(out, *fromRow(row))
	}
	return out
}

func fromRow(row dbq.OauthResource) *Resource {
	return &Resource{
		ID: row.ID, URI: row.Uri, ApplicationID: row.ApplicationID, ApplicationCode: row.ApplicationCode,
		Name: row.Name, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
