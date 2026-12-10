package role

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authcache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed repo. Tables: iam_roles +
// iam_role_permissions (many-to-many). Permissions are replaced
// wholesale by Persist.
type Repository struct{ q *dbq.Queries }

// NewRepository wires a repo.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{q: dbq.New(pool)}
}

// FindByID loads a role with hydrated permissions.
func (r *Repository) FindByID(ctx context.Context, id string) (*Role, error) {
	res, err := r.q.RoleFindByID(ctx, id)
	row, err := repocommon.One(res, err, "role repo")
	if row == nil || err != nil {
		return nil, err
	}
	role, err := rowToRole(*row)
	if err != nil {
		return nil, err
	}
	return r.hydrateOne(ctx, role)
}

// FindByName loads a role by unique name.
func (r *Repository) FindByName(ctx context.Context, name string) (*Role, error) {
	res, err := r.q.RoleFindByName(ctx, name)
	row, err := repocommon.One(res, err, "role repo")
	if row == nil || err != nil {
		return nil, err
	}
	role, err := rowToRole(*row)
	if err != nil {
		return nil, err
	}
	return r.hydrateOne(ctx, role)
}

// FindByShortNameInApps resolves a role by its UNPREFIXED short name within a
// set of applications. SDK-synced principal role assignments carry the bare
// role name (e.g. "hr-manager") rather than the canonical prefixed
// iam_roles.name ("hr:hr-manager"), so an exact FindByName misses; this finds
// the app-scoped role whose canonical name is "<appCode>:<shortName>". Returns
// (nil, nil) when no role in those applications has that short name.
func (r *Repository) FindByShortNameInApps(ctx context.Context, shortName string, appIDs []string) (*Role, error) {
	if shortName == "" || len(appIDs) == 0 {
		return nil, nil
	}
	res, err := r.q.RoleFindByShortNameInApps(ctx, dbq.RoleFindByShortNameInAppsParams{
		AppIds:    appIDs,
		ShortName: shortName,
	})
	row, err := repocommon.One(res, err, "role repo")
	if row == nil || err != nil {
		return nil, err
	}
	role, err := rowToRole(*row)
	if err != nil {
		return nil, err
	}
	return r.hydrateOne(ctx, role)
}

// FindAll returns every role with permissions hydrated.
func (r *Repository) FindAll(ctx context.Context) ([]Role, error) {
	rows, err := r.q.RoleFindAll(ctx)
	if err != nil {
		return nil, err
	}
	// A corrupted source on any one row fails the WHOLE list read (X-06:
	// "a list containing the row fails too") rather than silently skipping
	// or coercing that row.
	bare := make([]Role, 0, len(rows))
	for _, row := range rows {
		role, err := rowToRole(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *role)
	}
	return r.hydrateAll(ctx, bare)
}

// FindBySource returns every role with the supplied source value
// ("CODE", "DATABASE", or "SDK"), hydrated with permissions.
func (r *Repository) FindBySource(ctx context.Context, source Source) ([]Role, error) {
	rows, err := r.q.RoleFindBySource(ctx, string(source))
	if err != nil {
		return nil, err
	}
	// A corrupted source on any one row fails the WHOLE list read (X-06:
	// "a list containing the row fails too") rather than silently skipping
	// or coercing that row.
	bare := make([]Role, 0, len(rows))
	for _, row := range rows {
		role, err := rowToRole(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *role)
	}
	return r.hydrateAll(ctx, bare)
}

// CountAssignments reports how many principals currently have the
// named role assigned via iam_principal_roles. Used to guard CODE-role
// deletions: a stale code role still in use by principals shouldn't
// be silently removed.
func (r *Repository) CountAssignments(ctx context.Context, name string) (int64, error) {
	return r.q.RoleCountAssignments(ctx, name)
}

// FindByApplicationID returns every role whose application_id matches,
// hydrated with permissions.
func (r *Repository) FindByApplicationID(ctx context.Context, applicationID string) ([]Role, error) {
	rows, err := r.q.RoleFindByApplicationID(ctx, ids.PtrOf[ids.ApplicationID](&applicationID))
	if err != nil {
		return nil, err
	}
	// A corrupted source on any one row fails the WHOLE list read (X-06:
	// "a list containing the row fails too") rather than silently skipping
	// or coercing that row.
	bare := make([]Role, 0, len(rows))
	for _, row := range rows {
		role, err := rowToRole(row)
		if err != nil {
			return nil, err
		}
		bare = append(bare, *role)
	}
	return r.hydrateAll(ctx, bare)
}

// ApplicationCodes returns the distinct set of application_code values
// across all roles — backs GET /api/roles/filters/applications.
func (r *Repository) ApplicationCodes(ctx context.Context) ([]string, error) {
	rows, err := r.q.RoleApplicationCodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, s := range rows {
		if s != nil {
			out = append(out, *s)
		}
	}
	return out, nil
}

// ApplicationIDByCode resolves an application code to its id; "" when no such
// application exists. The domain's way of keeping iam_roles.application_id
// derivable from application_code (F18): a role is written with the id of the
// application that owns it.
func (r *Repository) ApplicationIDByCode(ctx context.Context, code string) (ids.ApplicationID, error) {
	row, err := r.q.ApplicationFindByCode(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("role repo: application by code: %w", err)
	}
	return row.ID, nil
}

// Persist implements usecasepgx.Persist[Role]. Replaces the role
// permissions wholesale.
func (r *Repository) Persist(ctx context.Context, role *Role, tx *usecasepgx.DbTx) error {
	q := r.q.WithTx(tx.Inner())
	if err := q.RoleUpsert(ctx, dbq.RoleUpsertParams{
		ID:              role.ID,
		ApplicationID:   role.ApplicationID,
		Name:            role.Name,
		DisplayName:     role.DisplayName,
		Description:     role.Description,
		ApplicationCode: nullIfEmpty(role.ApplicationCode),
		Source:          string(role.Source),
		ClientManaged:   role.ClientManaged,
		CreatedAt:       role.CreatedAt,
		UpdatedAt:       time.Now().UTC(),
	}); err != nil {
		return fmt.Errorf("role persist: %w", err)
	}
	if err := q.RolePermissionsClear(ctx, role.ID); err != nil {
		return err
	}
	for _, p := range role.Permissions {
		if err := q.RolePermissionInsert(ctx, dbq.RolePermissionInsertParams{
			RoleID:     role.ID,
			Permission: p,
		}); err != nil {
			return err
		}
	}
	return authcache.NotifyRole(ctx, tx.Inner(), role.Name)
}

// Delete removes the role; iam_role_permissions cascades.
func (r *Repository) Delete(ctx context.Context, role *Role, tx *usecasepgx.DbTx) error {
	if err := r.q.WithTx(tx.Inner()).RoleDelete(ctx, role.ID); err != nil {
		return err
	}
	return authcache.NotifyRole(ctx, tx.Inner(), role.Name)
}

// ── private helpers ───────────────────────────────────────────────────────

func (r *Repository) hydrateOne(ctx context.Context, role *Role) (*Role, error) {
	out, err := r.hydrateAll(ctx, []Role{*role})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

func (r *Repository) hydrateAll(ctx context.Context, roles []Role) ([]Role, error) {
	if len(roles) == 0 {
		return roles, nil
	}
	ids := make([]string, len(roles))
	for i, r := range roles {
		ids[i] = r.ID
	}
	rows, err := r.q.RolePermissionsForRoles(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string][]string, len(roles))
	for _, row := range rows {
		byID[row.RoleID] = append(byID[row.RoleID], row.Permission)
	}
	for i := range roles {
		perms := byID[roles[i].ID]
		slices.Sort(perms)
		if perms == nil {
			perms = []string{}
		}
		roles[i].Permissions = perms
	}
	return roles, nil
}

// rowToRole hydrates the entity from its row. A source value that isn't one
// of the known Source constants (junk written before write-boundary
// validation existed, or a hand-edited row) is a loud read error — never
// round-tripped as-is and never coerced to DATABASE, per the X-06 ruling.
// The row id is logged so the bad row can be found and fixed without a
// debugger.
func rowToRole(row dbq.IamRole) (*Role, error) {
	source, ok := ParseSource(row.Source)
	if !ok {
		slog.Error("role row has unrecognised source", "id", row.ID, "source", row.Source)
		return nil, usecase.Internal("CORRUPT_ROLE_SOURCE",
			fmt.Sprintf("role %s has an unrecognised source", row.ID), nil)
	}
	return &Role{
		ID:              row.ID,
		ApplicationID:   row.ApplicationID,
		Name:            row.Name,
		DisplayName:     row.DisplayName,
		Description:     row.Description,
		ApplicationCode: derefOrEmpty(row.ApplicationCode),
		Source:          source,
		ClientManaged:   row.ClientManaged,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
		Permissions:     []string{},
	}, nil
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
