package mailtype

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed mail type repository.
type Repository struct {
	q      *dbq.Queries
	meters *meter.Repository
}

// NewRepository wires a repository against a pgx pool.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{q: dbq.New(pool), meters: meter.NewRepository(pool)}
}

// FindByCode loads a type by its code; nil when there is none.
func (r *Repository) FindByCode(ctx context.Context, code string) (*Type, error) {
	res, err := r.q.MailTypeFindByCode(ctx, code)
	row, err := repocommon.One(res, err, "mail_types FindByCode")
	if row == nil || err != nil {
		return nil, err
	}
	return FromRow(*row), nil
}

// FindByID loads a type by its id; nil when there is none.
func (r *Repository) FindByID(ctx context.Context, id string) (*Type, error) {
	res, err := r.q.MailTypeFindByID(ctx, id)
	row, err := repocommon.One(res, err, "mail_types FindByID")
	if row == nil || err != nil {
		return nil, err
	}
	return FromRow(*row), nil
}

// FindByApplication lists an application's types by code.
func (r *Repository) FindByApplication(ctx context.Context, applicationID string) ([]Type, error) {
	rows, err := r.q.MailTypeFindByApplication(ctx, applicationID)
	if err != nil {
		return nil, fmt.Errorf("mail_types FindByApplication: %w", err)
	}
	return fromRows(rows), nil
}

// List lists every type, or those of one application code when applicationCode is not nil.
func (r *Repository) List(ctx context.Context, applicationCode *string) ([]Type, error) {
	rows, err := r.q.MailTypeList(ctx, applicationCode)
	if err != nil {
		return nil, fmt.Errorf("mail_types List: %w", err)
	}
	return fromRows(rows), nil
}

// Persist implements usecasepgx.Persist[Type] in the use case's transaction: an upsert of the
// declared fields (the code, the application and the meter are written once, at creation), the
// type's new platform meter when it has one, and the operator's settings only when SetSettings
// was called, so a sync never undoes them.
func (r *Repository) Persist(ctx context.Context, t *Type, tx *usecasepgx.DbTx) error {
	if m := t.NewMeter(); m != nil {
		if err := r.meters.Persist(ctx, m, tx); err != nil {
			return fmt.Errorf("mail_types persist: the type's meter: %w", err)
		}
	}
	q := r.q.WithTx(tx.Inner())
	err := q.MailTypeUpsert(ctx, dbq.MailTypeUpsertParams{
		ID: t.ID, Code: t.Code, ApplicationID: t.ApplicationID, ApplicationCode: t.ApplicationCode,
		Subdomain: t.Subdomain, Aggregate: t.Aggregate, MessageName: t.MessageName, Name: t.Name,
		Description: t.Description, DeclaredRepeatWindowSeconds: t.DeclaredRepeatWindowSeconds,
		MeterID: t.MeterID, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("mail_types persist: %w", err)
	}
	if t.settingsChanged {
		if err := q.MailTypeSetSettings(ctx, dbq.MailTypeSetSettingsParams{
			ID: t.ID, Essential: t.Essential, RepeatWindowSeconds: t.RepeatWindowSeconds, UpdatedAt: t.UpdatedAt,
		}); err != nil {
			return fmt.Errorf("mail_types settings: %w", err)
		}
	}
	return nil
}

// Delete implements usecasepgx.Persist[Type]. A type is never deleted: deliveries, limits and the
// record name it.
func (r *Repository) Delete(context.Context, *Type, *usecasepgx.DbTx) error {
	return fmt.Errorf("mail_types: a mail type is never deleted")
}

func fromRows(rows []dbq.MailType) []Type {
	out := make([]Type, 0, len(rows))
	for _, row := range rows {
		out = append(out, *FromRow(row))
	}
	return out
}

// FromRow is a type from its row (the mail sender reads types in its own transaction).
func FromRow(row dbq.MailType) *Type {
	return &Type{
		ID: row.ID, Code: row.Code, ApplicationID: row.ApplicationID, ApplicationCode: row.ApplicationCode,
		Subdomain: row.Subdomain, Aggregate: row.Aggregate, MessageName: row.MessageName, Name: row.Name,
		Description: row.Description, DeclaredRepeatWindowSeconds: row.DeclaredRepeatWindowSeconds,
		RepeatWindowSeconds: row.RepeatWindowSeconds, Essential: row.Essential, MeterID: row.MeterID,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
