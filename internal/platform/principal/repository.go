package principal

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authcache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/versioncache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// Repository is the Postgres-backed principal repo.
//
// Phase 3c scope: the base Persist writes the iam_principals row and
// nothing else. The junction tables (iam_principal_roles,
// iam_client_access_grants, iam_principal_application_access) are
// deliberately left alone by Persist so unrelated writers (login
// last-login bumps, create-user) can't clobber a junction they never
// loaded. The ops that OWN a junction opt into writing it in the SAME
// transaction as the domain event via a wrapper persister:
//   - RolesPersister → iam_principal_roles
//     (assign_roles, sync_idp_roles, sync_principals)
//   - AppAccessPersister → iam_principal_application_access
//     (assign_application_access)
//
// Client-access grants are their own aggregate (ClientAccessGrantRepo).
// Delete still cleans the non-cascade junctions to avoid orphans (only
// iam_principal_roles has FK ON DELETE CASCADE; the other two don't).
//
// User-identity fields are stored as flat columns on iam_principals
// (email, idp_type, external_idp_id, password_hash, last_login_at) —
// not as JSONB. The entity exposes UserIdentity{} as a struct for API
// shape; fields with no backing column (email_verified, first_name,
// last_name, picture_url, phone) are zero-valued on read and dropped
// on write.
type Repository struct {
	q    *dbq.Queries
	pool *pgxpool.Pool

	// VersionCache, when set, is bumped on every write below so a principal's
	// cached "last changed at" (see GET /api/principals/{id}/version) reflects
	// the change without waiting for that cache's own fallback query to run.
	// Nil-safe: an unset VersionCache means the endpoint always falls back to
	// LookupVersion directly.
	VersionCache versioncache.Store
}

// NewRepository wires a repo.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{q: dbq.New(pool), pool: pool}
}

// bumpVersion publishes now as principalID's new version, if a VersionCache
// is configured. No-op otherwise.
func (r *Repository) bumpVersion(ctx context.Context, principalID ids.PrincipalID, now time.Time) {
	if r.VersionCache != nil {
		r.VersionCache.Bump(ctx, string(principalID), now)
	}
}

// LookupVersion computes a principal's current version straight from
// Postgres: the later of the principal row's own updated_at and the
// updated_at of any role it holds (a role's permissions can change without
// the principal row itself changing). Used as versioncache.Reader's
// FallbackFunc.
func (r *Repository) LookupVersion(ctx context.Context, principalID ids.PrincipalID) (time.Time, error) {
	var at time.Time
	err := r.pool.QueryRow(ctx, `
		SELECT GREATEST(
			p.updated_at,
			COALESCE((
				SELECT MAX(r.updated_at)
				FROM iam_principal_roles pr
				JOIN iam_roles r ON r.name = pr.role_name
				WHERE pr.principal_id = p.id
			), p.updated_at)
		)
		FROM iam_principals p
		WHERE p.id = $1`, principalID).Scan(&at)
	if err != nil {
		return time.Time{}, fmt.Errorf("principal repo: lookup version: %w", err)
	}
	return at, nil
}

// FindClientAdminEmails returns the emails of active client-administrators whose
// home client is clientID — used to notify them of a pending lost-device reset
// (Phase 8). Matches the seeded platform:client-admin role.
func (r *Repository) FindClientAdminEmails(ctx context.Context, clientID string) ([]string, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT DISTINCT p.email
		   FROM iam_principals p
		   JOIN iam_principal_roles pr ON pr.principal_id = p.id
		  WHERE pr.role_name = 'platform:client-admin'
		    AND p.active = TRUE
		    AND p.email IS NOT NULL
		    AND p.client_id = $1`, clientID)
	if err != nil {
		return nil, fmt.Errorf("find client admins: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		out = append(out, email)
	}
	return out, rows.Err()
}

// FindByID loads a principal by id, with role assignments hydrated
// from iam_principal_roles.
func (r *Repository) FindByID(ctx context.Context, id ids.PrincipalID) (*Principal, error) {
	res, err := r.q.PrincipalFindByID(ctx, id)
	row, err := repocommon.One(res, err, "principal repo")
	if row == nil || err != nil {
		return nil, err
	}
	p, err := rowToPrincipal(*row)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateRoles(ctx, p); err != nil {
		return nil, err
	}
	if err := r.hydrateClientAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := r.hydrateAppAccess(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// FindByEmail loads a user-type principal by email, with role
// assignments hydrated from iam_principal_roles.
//
// Matching is case-insensitive: the input is lower-cased + trimmed here and the
// query compares `LOWER(email) = $1`. Callers receive the email verbatim from
// external sources whose casing we don't control — e.g. an OIDC IdP like Entra
// returns "John.Doe@contoso.com", and the internal login form passes whatever
// the user typed. Without this, a case-only difference made the old `email = $1`
// exact-match miss the existing (lower-cased) row, which broke federated login
// (auto-provision then hit the EMAIL_EXISTS uniqueness check) and password
// login. LOWER(email) also matches any legacy mixed-case row so the login
// self-heal (LowercaseEmail) can normalise it in place.
func (r *Repository) FindByEmail(ctx context.Context, email string) (*Principal, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	res, err := r.q.PrincipalFindByEmail(ctx, &email)
	row, err := repocommon.One(res, err, "principal repo")
	if row == nil || err != nil {
		return nil, err
	}
	p, err := rowToPrincipal(*row)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateRoles(ctx, p); err != nil {
		return nil, err
	}
	if err := r.hydrateClientAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := r.hydrateAppAccess(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// hydrateClientAccess populates p.AssignedClients from iam_client_access_grants
// and p.ClientIdentifierMap (client id → identifier) from tnt_clients for the
// home + granted clients.
//
// The identifier map is what makes the JWT `clients` claim carry "id:identifier"
// pairs (e.g. "clt_abc:spar"). SDK consumers (the Laravel FlowCatalystUser) split
// on ":" and match the identifier against their tenant code — without it every
// login fails closed with "No access to this tenant". Inline SQL, matching the
// hydrateRoles pattern, to avoid a sqlc regen for two trivial reads.
func (r *Repository) hydrateClientAccess(ctx context.Context, p *Principal) error {
	if r.pool == nil || p == nil {
		return nil
	}
	// Granted clients (the access-grants junction).
	rows, err := r.pool.Query(ctx,
		`SELECT client_id FROM iam_client_access_grants WHERE principal_id = $1 ORDER BY client_id`, p.ID)
	if err != nil {
		return fmt.Errorf("principal client grants: %w", err)
	}
	granted := make([]string, 0)
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			rows.Close()
			return fmt.Errorf("principal client grants scan: %w", err)
		}
		granted = append(granted, cid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("principal client grants: %w", err)
	}
	p.AssignedClients = ids.Typed[ids.ClientID](granted)

	// Identifier lookup for the home + granted client ids.
	idSet := make(map[string]struct{}, len(granted)+1)
	for _, c := range granted {
		idSet[c] = struct{}{}
	}
	if p.ClientID != nil && *p.ClientID != "" {
		idSet[string(*p.ClientID)] = struct{}{}
	}
	if len(idSet) == 0 {
		return nil
	}
	cids := make([]string, 0, len(idSet))
	for id := range idSet {
		cids = append(cids, id)
	}
	idRows, err := r.pool.Query(ctx,
		`SELECT id, identifier FROM tnt_clients WHERE id = ANY($1)`, cids)
	if err != nil {
		return fmt.Errorf("client identifiers: %w", err)
	}
	defer idRows.Close()
	idMap := make(map[ids.ClientID]string, len(cids))
	for idRows.Next() {
		var id, identifier string
		if err := idRows.Scan(&id, &identifier); err != nil {
			return fmt.Errorf("client identifiers scan: %w", err)
		}
		idMap[ids.ClientID(id)] = identifier
	}
	if err := idRows.Err(); err != nil {
		return fmt.Errorf("client identifiers: %w", err)
	}
	p.ClientIdentifierMap = idMap
	return nil
}

// hydrateRoles populates p.Roles from iam_principal_roles. Returns nil
// for a principal with no role assignments (Roles stays an empty slice
// from rowToPrincipal). Inline SQL rather than a sqlc-generated query
// to avoid a regen step — the row shape (principal_id, role_name,
// assignment_source, assigned_at) is stable and the query is trivial.
func (r *Repository) hydrateRoles(ctx context.Context, p *Principal) error {
	if r.pool == nil || p == nil {
		return nil
	}
	rows, err := r.pool.Query(ctx,
		`SELECT role_name, assignment_source, assigned_at
		 FROM iam_principal_roles
		 WHERE principal_id = $1
		 ORDER BY assigned_at`, p.ID)
	if err != nil {
		return fmt.Errorf("principal roles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ra serviceaccount.RoleAssignment
		var src *string
		if err := rows.Scan(&ra.Role, &src, &ra.AssignedAt); err != nil {
			return fmt.Errorf("principal roles scan: %w", err)
		}
		ra.AssignmentSource = src
		p.Roles = append(p.Roles, ra)
	}
	return rows.Err()
}

// hydrateAppAccess populates p.AccessibleApplicationIDs from
// iam_principal_application_access. Mirrors hydrateRoles /
// hydrateClientAccess: inline SQL, an empty slice when the user has no
// grants. Without this the application-access list endpoint and the JWT
// `applications` claim (see auth/provider.BuildClaims) always read empty,
// even after assign_application_access has written the junction.
func (r *Repository) hydrateAppAccess(ctx context.Context, p *Principal) error {
	if r.pool == nil || p == nil {
		return nil
	}
	// LEFT JOIN so a binding whose application row is missing still yields the
	// id — the junction has no FK, so that is representable, and dropping the
	// binding would silently narrow the principal's access.
	rows, err := r.pool.Query(ctx,
		`SELECT a.application_id, ap.code
		 FROM iam_principal_application_access a
		 LEFT JOIN app_applications ap ON ap.id = a.application_id
		 WHERE a.principal_id = $1
		 ORDER BY a.application_id`, p.ID)
	if err != nil {
		return fmt.Errorf("principal application access: %w", err)
	}
	defer rows.Close()
	appIDs := make([]ids.ApplicationID, 0)
	codes := make(map[ids.ApplicationID]string)
	for rows.Next() {
		var id string
		var code *string
		if err := rows.Scan(&id, &code); err != nil {
			return fmt.Errorf("principal application access scan: %w", err)
		}
		appIDs = append(appIDs, ids.ApplicationID(id))
		if code != nil && *code != "" {
			codes[ids.ApplicationID(id)] = *code
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("principal application access: %w", err)
	}
	p.AccessibleApplicationIDs = appIDs
	p.ApplicationCodeMap = codes
	return nil
}

// FindByServiceAccount loads the SERVICE-type principal linked to the
// given service-account row, fully hydrated (roles, client access,
// application access) — the same shape FindByID returns. Used both to
// translate a SA id into the principal id its FKs reference (e.g.
// `app_applications.service_account_id`, which has a FK to
// `iam_principals.id` per migration 028) and by the service-account roles
// endpoints, whose roles live on this principal.
//
// Application access matters here because this is also the load path behind
// the admin token mint (POST /api/service-accounts/{id}/token): hydrating
// roles alone minted tokens whose `applications` claim was always empty,
// so an app-scoped SA's token claimed no application reach at all.
func (r *Repository) FindByServiceAccount(ctx context.Context, serviceAccountID string) (*Principal, error) {
	res, err := r.q.PrincipalFindByServiceAccount(ctx, &serviceAccountID)
	row, err := repocommon.One(res, err, "principal repo")
	if row == nil || err != nil {
		return nil, err
	}
	p, err := rowToPrincipal(*row)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateRoles(ctx, p); err != nil {
		return nil, err
	}
	if err := r.hydrateClientAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := r.hydrateAppAccess(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// FindByRole lists every USER principal currently holding the given role
// name (e.g. "developer"), with role assignments hydrated in bulk. Backs the
// Developer Users admin page; generalises the previous hardcoded
// FindClientAdminEmails query into a reusable role-membership lookup.
func (r *Repository) FindByRole(ctx context.Context, roleName string) ([]Principal, error) {
	rows, err := r.q.PrincipalFindByRole(ctx, roleName)
	if err != nil {
		return nil, err
	}
	// A corrupted type or scope on any one row fails the WHOLE list read
	// (X-06: "a list containing the row fails too") rather than silently
	// skipping or coercing that row.
	out := make([]Principal, 0, len(rows))
	for _, row := range rows {
		p, err := rowToPrincipal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	if err := r.hydrateRolesAll(ctx, out); err != nil {
		return nil, err
	}
	// Granted clients too: the developer-users list scopes partners by them
	// and returns them, as the principal list does.
	if err := r.hydrateClientGrantsAll(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// FindUsersByEmailDomain lists every USER principal whose email is on the
// given domain, roles hydrated. Backs the email-domain provider-move flow
// (converting a domain's OIDC-provisioned users back to internal auth).
func (r *Repository) FindUsersByEmailDomain(ctx context.Context, domain string) ([]Principal, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	rows, err := r.q.PrincipalFindUsersByEmailDomain(ctx, &d)
	if err != nil {
		return nil, err
	}
	// A corrupted type or scope on any one row fails the WHOLE list read
	// (X-06: "a list containing the row fails too") rather than silently
	// skipping or coercing that row.
	out := make([]Principal, 0, len(rows))
	for _, row := range rows {
		p, err := rowToPrincipal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	if err := r.hydrateRolesAll(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// FindAll lists every principal, with role assignments and granted-client
// access hydrated in bulk (two `= ANY` queries total, not 2N). Without the
// hydration every row in the list endpoint serialized `roles: []` /
// `grantedClientIds: []`, the `?roles=` filter could never match, and
// principalMatchesClient's granted-clients branch was dead code.
func (r *Repository) FindAll(ctx context.Context) ([]Principal, error) {
	rows, err := r.q.PrincipalFindAll(ctx)
	if err != nil {
		return nil, err
	}
	// A corrupted type or scope on any one row fails the WHOLE list read
	// (X-06: "a list containing the row fails too") rather than silently
	// skipping or coercing that row.
	out := make([]Principal, 0, len(rows))
	for _, row := range rows {
		p, err := rowToPrincipal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	if err := r.hydrateRolesAll(ctx, out); err != nil {
		return nil, err
	}
	if err := r.hydrateClientGrantsAll(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// principalIndex builds the id → *Principal lookup plus the id list used by
// the batched hydrators below.
func principalIndex(ps []Principal) (map[ids.PrincipalID]*Principal, []string) {
	idx := make(map[ids.PrincipalID]*Principal, len(ps))
	pids := make([]string, 0, len(ps))
	for i := range ps {
		idx[ps[i].ID] = &ps[i]
		pids = append(pids, string(ps[i].ID))
	}
	return idx, pids
}

// hydrateRolesAll is the batched form of hydrateRoles: one
// `principal_id = ANY($1)` query populates .Roles for every principal in ps,
// so FindAll doesn't pay one roles query per row.
func (r *Repository) hydrateRolesAll(ctx context.Context, ps []Principal) error {
	if r.pool == nil || len(ps) == 0 {
		return nil
	}
	idx, pids := principalIndex(ps)
	rows, err := r.pool.Query(ctx,
		`SELECT principal_id, role_name, assignment_source, assigned_at
		 FROM iam_principal_roles
		 WHERE principal_id = ANY($1)
		 ORDER BY assigned_at`, pids)
	if err != nil {
		return fmt.Errorf("principal roles (bulk): %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		var ra serviceaccount.RoleAssignment
		var src *string
		if err := rows.Scan(&pid, &ra.Role, &src, &ra.AssignedAt); err != nil {
			return fmt.Errorf("principal roles (bulk) scan: %w", err)
		}
		ra.AssignmentSource = src
		if p := idx[ids.PrincipalID(pid)]; p != nil {
			p.Roles = append(p.Roles, ra)
		}
	}
	return rows.Err()
}

// hydrateClientGrantsAll is the batched form of hydrateClientAccess's
// granted-clients read: one `principal_id = ANY($1)` query populates
// .AssignedClients for every principal in ps. The per-principal identifier
// map (ClientIdentifierMap) is deliberately NOT hydrated here — it exists
// for the JWT `clients` claim on the single-principal auth paths, and the
// list endpoint doesn't serialize it.
func (r *Repository) hydrateClientGrantsAll(ctx context.Context, ps []Principal) error {
	if r.pool == nil || len(ps) == 0 {
		return nil
	}
	idx, pids := principalIndex(ps)
	rows, err := r.pool.Query(ctx,
		`SELECT principal_id, client_id
		 FROM iam_client_access_grants
		 WHERE principal_id = ANY($1)
		 ORDER BY client_id`, pids)
	if err != nil {
		return fmt.Errorf("principal client grants (bulk): %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var pid, cid string
		if err := rows.Scan(&pid, &cid); err != nil {
			return fmt.Errorf("principal client grants (bulk) scan: %w", err)
		}
		if p := idx[ids.PrincipalID(pid)]; p != nil {
			p.AssignedClients = append(p.AssignedClients, ids.ClientID(cid))
		}
	}
	return rows.Err()
}

// Persist implements usecasepgx.Persist[Principal].
func (r *Repository) Persist(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	now := time.Now().UTC()

	// Never demote the last all-applications administrator (see last_admin.go).
	if err := r.guardLastAdminOnPersist(ctx, p, tx); err != nil {
		return err
	}

	var email, emailDomain, idpType, externalIdpID, passwordHash *string
	var lastLoginAt *time.Time
	var devClientSecretRef *string
	var devClientSecretUpdatedAt *time.Time

	if p.UserIdentity != nil {
		// Normalise on the way to the DB: every write to the email column goes
		// through Persist, so lower-casing here guarantees the stored value (and
		// the derived email_domain) is always lower-case, regardless of which
		// operation built the entity. Pairs with the lower-cased lookup in
		// FindByEmail. Trim too, so stray whitespace never lands in a key column.
		em := strings.ToLower(strings.TrimSpace(p.UserIdentity.Email))
		email = &em
		if domain := domainOf(em); domain != "" {
			emailDomain = &domain
		}
		if p.UserIdentity.Provider != nil {
			idpType = p.UserIdentity.Provider
		}
		if p.UserIdentity.ExternalID != nil {
			externalIdpID = p.UserIdentity.ExternalID
		}
		if p.UserIdentity.PasswordHash != nil {
			passwordHash = p.UserIdentity.PasswordHash
		}
		if p.UserIdentity.LastLoginAt != nil {
			lastLoginAt = p.UserIdentity.LastLoginAt
		}
		devClientSecretRef = p.UserIdentity.DevClientSecretRef
		devClientSecretUpdatedAt = p.UserIdentity.DevClientSecretUpdatedAt
	}
	// USER without an explicit provider defaults to INTERNAL.
	if idpType == nil && p.Type == TypeUser {
		internal := "INTERNAL"
		idpType = &internal
	}
	// ExternalIdentity, when present, wins for the IDP columns.
	if p.ExternalIdentity != nil {
		provider := p.ExternalIdentity.ProviderID
		if provider != "" {
			idpType = &provider
		}
		ext := p.ExternalIdentity.ExternalID
		externalIdpID = &ext
	}

	scope := string(p.Scope)
	if err := r.q.WithTx(tx.Inner()).PrincipalUpsert(ctx, dbq.PrincipalUpsertParams{
		ID:                       p.ID,
		Type:                     string(p.Type),
		Scope:                    &scope,
		ClientID:                 ids.PtrOf[ids.ClientID](ids.StringPtr(p.ClientID)),
		ApplicationID:            ids.PtrOf[ids.ApplicationID](ids.StringPtr(p.ApplicationID)),
		Name:                     p.Name,
		Active:                   p.Active,
		Email:                    email,
		EmailDomain:              emailDomain,
		IdpType:                  idpType,
		ExternalIdpID:            externalIdpID,
		PasswordHash:             passwordHash,
		LastLoginAt:              lastLoginAt,
		ServiceAccountID:         p.ServiceAccountID,
		AllApplications:          p.AllApplications,
		CreatedAt:                p.CreatedAt,
		UpdatedAt:                now,
		DevClientSecretRef:       devClientSecretRef,
		DevClientSecretUpdatedAt: devClientSecretUpdatedAt,
		Synthetic:                p.Synthetic,
	}); err != nil {
		return err
	}
	if p.InvalidateSessions {
		stamp := SessionStamp(now)
		if err := r.q.WithTx(tx.Inner()).PrincipalBumpSessionsValidAfter(ctx, dbq.PrincipalBumpSessionsValidAfterParams{
			ID: p.ID, SessionsValidAfter: &stamp,
		}); err != nil {
			return fmt.Errorf("invalidate sessions: %w", err)
		}
		// The session and opaque access-token rows go in the same transaction,
		// so they do not linger until expiry (the stamp alone already refuses them).
		if _, err := r.q.WithTx(tx.Inner()).SessionDeleteByPrincipal(ctx, p.ID); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}
		if _, err := r.q.WithTx(tx.Inner()).AccessTokenDeleteByPrincipal(ctx, p.ID); err != nil {
			return fmt.Errorf("end access tokens: %w", err)
		}
		p.SessionsValidAfter = &stamp
		p.InvalidateSessions = false
	}
	if err := authcache.NotifyPrincipal(ctx, tx.Inner(), string(p.ID)); err != nil {
		return fmt.Errorf("notify auth cache: %w", err)
	}
	r.bumpVersion(ctx, p.ID, now)
	return nil
}

// InvalidateSessions ends every browser session and opaque access token the
// principal holds that was minted before now (see Principal.SessionsValidAfter)
// and returns the stamp it stored. A session minted after the call, even in the
// same second, counts.
func (r *Repository) InvalidateSessions(ctx context.Context, principalID ids.PrincipalID) (time.Time, error) {
	stamp := SessionStamp(time.Now())
	// Stamp and session/token rows in one transaction.
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalidate sessions: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := r.q.WithTx(tx)
	if err := q.PrincipalBumpSessionsValidAfter(ctx, dbq.PrincipalBumpSessionsValidAfterParams{
		ID: principalID, SessionsValidAfter: &stamp,
	}); err != nil {
		return time.Time{}, fmt.Errorf("invalidate sessions: %w", err)
	}
	if _, err := q.SessionDeleteByPrincipal(ctx, principalID); err != nil {
		return time.Time{}, fmt.Errorf("end sessions: %w", err)
	}
	if _, err := q.AccessTokenDeleteByPrincipal(ctx, principalID); err != nil {
		return time.Time{}, fmt.Errorf("end access tokens: %w", err)
	}
	if err := authcache.NotifyPrincipal(ctx, tx, string(principalID)); err != nil {
		return time.Time{}, fmt.Errorf("notify auth cache: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, fmt.Errorf("invalidate sessions: %w", err)
	}
	return stamp, nil
}

// replaceRolesTx rewrites iam_principal_roles for p from p.Roles within
// tx (clear-then-insert, so the junction exactly mirrors the entity's
// hydrated role set). Run by RolesPersister AFTER the base Persist, so
// the iam_principals row exists for the FK on a freshly-created user.
// ON CONFLICT makes a duplicate role name in the input a no-op rather
// than a primary-key error.
func (r *Repository) replaceRolesTx(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	q := tx.Inner()
	if _, err := q.Exec(ctx,
		`DELETE FROM iam_principal_roles WHERE principal_id = $1`, p.ID); err != nil {
		return fmt.Errorf("clear principal roles: %w", err)
	}
	for _, ra := range p.Roles {
		if _, err := q.Exec(ctx,
			`INSERT INTO iam_principal_roles
			     (principal_id, role_name, assignment_source, assigned_at)
			 VALUES ($1, $2, $3, $4)
			 ON CONFLICT (principal_id, role_name) DO UPDATE
			     SET assignment_source = EXCLUDED.assignment_source,
			         assigned_at       = EXCLUDED.assigned_at`,
			p.ID, ra.Role, ra.AssignmentSource, ra.AssignedAt); err != nil {
			return fmt.Errorf("insert principal role %q: %w", ra.Role, err)
		}
	}
	return nil
}

// replaceAppAccessTx rewrites iam_principal_application_access for p from
// p.AccessibleApplicationIDs within tx. The app-access analogue of
// replaceRolesTx; see RolesPersister.
func (r *Repository) replaceAppAccessTx(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	q := tx.Inner()
	if _, err := q.Exec(ctx,
		`DELETE FROM iam_principal_application_access WHERE principal_id = $1`, p.ID); err != nil {
		return fmt.Errorf("clear principal application access: %w", err)
	}
	return r.grantAppAccessTx(ctx, p, tx)
}

// grantAppAccessTx adds a row for each of p.AccessibleApplicationIDs within tx
// and removes none: an id already granted is left as it is, and a granted id
// missing from the slice keeps its row. The additive half of replaceAppAccessTx.
func (r *Repository) grantAppAccessTx(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	q := tx.Inner()
	for _, appID := range p.AccessibleApplicationIDs {
		if _, err := q.Exec(ctx,
			`INSERT INTO iam_principal_application_access (principal_id, application_id)
			 VALUES ($1, $2)
			 ON CONFLICT (principal_id, application_id) DO NOTHING`,
			p.ID, appID); err != nil {
			return fmt.Errorf("insert principal application access %q: %w", appID, err)
		}
	}
	return nil
}

// ClientAssociationPersister adapts the principal repo so usecaseop.Save
// also inserts a set of client-access grants for the principal, in the SAME
// transaction as the principal-row upsert and its domain event. It is used by
// SetClientAssociation's TO_PARTNER promotion, which must keep the user's old
// home client (and add the new one) as PARTNER access grants atomically with the
// scope change. GrantClientIDs that already have a grant are skipped (idempotent,
// matching the prior per-grant existence check). Delete is promoted from the
// embedded *Repository.
//
// NB: folding the grants into the principal save means the per-grant
// ClientAccessGranted events are not separately emitted — the grant ROWS (the
// authorization state) are still written, and the operation remains atomic.
type ClientAssociationPersister struct {
	*Repository
	Grants *ClientAccessGrantRepo
	// GrantClientIDs is the set of client ids to grant the principal.
	GrantClientIDs []string
	// GrantedBy is the acting principal recorded on each new grant row.
	GrantedBy string
	// ReplaceAppAccess also rewrites the application-access junction from
	// p.AccessibleApplicationIDs, for a caller that sets both at once.
	ReplaceAppAccess bool
}

// Persist upserts the principal row, then inserts any missing client-access
// grants for it within the same transaction.
func (cp ClientAssociationPersister) Persist(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	// Explicit selector on Persist avoids recursing into this method.
	if err := cp.Repository.Persist(ctx, p, tx); err != nil {
		return err
	}
	if cp.ReplaceAppAccess {
		if err := cp.replaceAppAccessTx(ctx, p, tx); err != nil {
			return err
		}
	}
	if cp.Grants == nil {
		return nil
	}
	q := tx.Inner()
	now := time.Now().UTC()
	for _, cid := range cp.GrantClientIDs {
		// Idempotent: a grant for (principal, client) already present is left
		// untouched, mirroring the prior FindByPrincipalAndClient skip. ON
		// CONFLICT on the natural key keeps this safe even under a race.
		grant := NewClientAccessGrant(p.ID, ids.ClientID(cid), ids.PrincipalID(cp.GrantedBy))
		if _, err := q.Exec(ctx,
			`INSERT INTO iam_client_access_grants
			     (id, principal_id, client_id, granted_by, granted_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (principal_id, client_id) DO NOTHING`,
			grant.ID, grant.PrincipalID, grant.ClientID, grant.GrantedBy, grant.GrantedAt, grant.CreatedAt, now); err != nil {
			return fmt.Errorf("insert client access grant for client %q: %w", cid, err)
		}
	}
	return nil
}

// RolesPersister adapts the principal repo so usecaseop.Save / usecaseop.Sync
// also rewrite iam_principal_roles from the principal's (hydrated) Roles
// slice, in the same transaction as the domain event. The ops that own
// the role set (assign_roles, sync_idp_roles, sync_principals) use it;
// every other writer uses the base repo, whose Persist leaves the
// junction untouched. Delete is promoted from the embedded *Repository.
type RolesPersister struct{ *Repository }

// Persist upserts the principal row, then replaces its role junction.
func (rp RolesPersister) Persist(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	// Qualify the embedded repo explicitly — bare rp.Persist would recurse
	// into this method. replaceRolesTx isn't shadowed, so it promotes directly.
	if err := rp.Repository.Persist(ctx, p, tx); err != nil {
		return err
	}
	return rp.replaceRolesTx(ctx, p, tx)
}

// RolesAndAppGrantPersister is RolesPersister plus an additive application-access
// write: each of p.AccessibleApplicationIDs is granted, and no existing grant is
// removed. Used where a user is created on an application's behalf (SDK
// principal sync, application invite): the new user gets that application, and
// a principal the same write merely updates (loaded with or without its grants,
// as FindAll does) cannot lose one.
type RolesAndAppGrantPersister struct{ *Repository }

// Persist upserts the principal row, replaces its role junction, then adds its
// application grants.
func (rp RolesAndAppGrantPersister) Persist(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	if err := rp.Repository.Persist(ctx, p, tx); err != nil {
		return err
	}
	if err := rp.replaceRolesTx(ctx, p, tx); err != nil {
		return err
	}
	return rp.grantAppAccessTx(ctx, p, tx)
}

// AppAccessPersister is the application-access analogue of RolesPersister:
// Persist also rewrites iam_principal_application_access from
// p.AccessibleApplicationIDs. Used by assign_application_access.
type AppAccessPersister struct{ *Repository }

// Persist upserts the principal row, then replaces its app-access junction.
func (ap AppAccessPersister) Persist(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	// Explicit selector on Persist avoids recursing into this method; the
	// junction helper isn't shadowed and promotes directly.
	if err := ap.Repository.Persist(ctx, p, tx); err != nil {
		return err
	}
	return ap.replaceAppAccessTx(ctx, p, tx)
}

// RolesAndAppAccessPersister writes BOTH the role (iam_principal_roles) and
// application-access (iam_principal_application_access) junctions alongside
// the principal row, in one transaction. Used by application service-account
// provisioning, which must atomically assign the application-service role AND
// pin the SA's principal to its own application — neither RolesPersister nor
// AppAccessPersister alone covers both junctions.
type RolesAndAppAccessPersister struct{ *Repository }

// Persist upserts the principal row, then replaces its role and app-access
// junctions.
func (rap RolesAndAppAccessPersister) Persist(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	// Explicit selector avoids recursing into this method; the junction
	// helpers aren't shadowed and promote directly.
	if err := rap.Repository.Persist(ctx, p, tx); err != nil {
		return err
	}
	if err := rap.replaceRolesTx(ctx, p, tx); err != nil {
		return err
	}
	return rap.replaceAppAccessTx(ctx, p, tx)
}

// UpdatePasswordHash overwrites only the password_hash for a principal. Used by
// the login flow to transparently re-encode a legacy hash (e.g. an upstream
// Laravel argon2i hash) to the native scheme after a successful verify. A
// direct UPDATE — not a domain event — because it's an internal migration, not
// a user-initiated password change.
func (r *Repository) UpdatePasswordHash(ctx context.Context, principalID ids.PrincipalID, hash string) error {
	now := time.Now().UTC()
	if _, err := r.pool.Exec(ctx,
		`UPDATE iam_principals SET password_hash = $1, updated_at = $2 WHERE id = $3`,
		hash, now, principalID); err != nil {
		return err
	}
	r.bumpVersion(ctx, principalID, now)
	return nil
}

// RewriteDevClientSecretRef overwrites only dev_client_secret_ref for a
// principal — the lazy migration that runs after /oauth/token verifies a
// developer client_credentials secret against an older (encrypted, or
// hashed-under-a-previous-key) shape, so the row reads "hashed:v1:…" under
// the current key from then on. Like UpdatePasswordHash, a direct UPDATE
// rather than a domain event: an internal at-rest-format upgrade triggered
// by a read, not a user-initiated credential change. Callers should treat
// any error as non-fatal — the caller has already authenticated.
func (r *Repository) RewriteDevClientSecretRef(ctx context.Context, principalID ids.PrincipalID, newRef string) error {
	now := time.Now().UTC()
	if _, err := r.pool.Exec(ctx,
		`UPDATE iam_principals SET dev_client_secret_ref = $1, dev_client_secret_updated_at = $2, updated_at = $3 WHERE id = $4`,
		newRef, now, now, principalID); err != nil {
		return err
	}
	r.bumpVersion(ctx, principalID, now)
	return nil
}

// ChangePasswordHash is the user-initiated password change: it overwrites the
// password hash and ends the principal's earlier browser sessions in ONE
// statement, so there is no window where the new password is live and an old
// session still counts. It returns the stamp stored; the caller mints the
// replacement session after this returns. (UpdatePasswordHash, the silent
// legacy re-encode, deliberately does not do this.)
func (r *Repository) ChangePasswordHash(ctx context.Context, principalID ids.PrincipalID, hash string) (time.Time, error) {
	now := time.Now().UTC()
	stamp := SessionStamp(now)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`UPDATE iam_principals
		    SET password_hash = $1, updated_at = $2,
		        sessions_valid_after = GREATEST(COALESCE(sessions_valid_after, $3), $3)
		  WHERE id = $4`,
		hash, now, stamp, principalID); err != nil {
		return time.Time{}, err
	}
	if _, err := r.q.WithTx(tx).SessionDeleteByPrincipal(ctx, principalID); err != nil {
		return time.Time{}, err
	}
	if _, err := r.q.WithTx(tx).AccessTokenDeleteByPrincipal(ctx, principalID); err != nil {
		return time.Time{}, err
	}
	if err := authcache.NotifyPrincipal(ctx, tx, string(principalID)); err != nil {
		return time.Time{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, err
	}
	r.bumpVersion(ctx, principalID, now)
	return stamp, nil
}

// LowercaseEmail normalises a principal's stored email (and the derived
// email_domain) to lower-case in place, but only when it isn't already
// normalised — an already-lower-case row triggers no write. Like
// UpdatePasswordHash, this is a transparent migration of a legacy row run after
// a successful login, not a user-initiated change, so it's a direct UPDATE
// rather than a domain event. It also rewrites p.UserIdentity.Email in memory so
// the caller's principal reflects the stored value. Callers should treat any
// error as non-fatal: the user is already authenticated; healing can wait for
// the next login.
func (r *Repository) LowercaseEmail(ctx context.Context, p *Principal) error {
	if p == nil || p.UserIdentity == nil {
		return nil
	}
	lowered := strings.ToLower(strings.TrimSpace(p.UserIdentity.Email))
	if lowered == p.UserIdentity.Email {
		return nil // already normalised — no write
	}
	var domainPtr *string
	if d := domainOf(lowered); d != "" {
		domainPtr = &d
	}
	now := time.Now().UTC()
	if _, err := r.pool.Exec(ctx,
		`UPDATE iam_principals SET email = $1, email_domain = $2, updated_at = $3 WHERE id = $4`,
		lowered, domainPtr, now, p.ID); err != nil {
		return fmt.Errorf("principal repo: lowercase email: %w", err)
	}
	p.UserIdentity.Email = lowered
	_ = authcache.NotifyPrincipal(ctx, r.pool, string(p.ID))
	r.bumpVersion(ctx, p.ID, now)
	return nil
}

// Delete removes the principal with the rows that carry no foreign key to it:
// the two access junctions, and the transactional sign-in rows (browser
// sessions, opaque access tokens, pending email PINs, remembered devices,
// reset-approval requests; migration 114 / 175 / 189, docs/foreign-keys.md).
// The configuration children (role assignments, MFA methods, recovery codes,
// passkeys) go with the row by ON DELETE CASCADE.
func (r *Repository) Delete(ctx context.Context, p *Principal, tx *usecasepgx.DbTx) error {
	if err := r.guardLastAdminOnDelete(ctx, p, tx); err != nil {
		return err
	}
	q := r.q.WithTx(tx.Inner())
	for _, del := range []func(context.Context, ids.PrincipalID) error{
		q.PrincipalApplicationAccessClear,
		q.PrincipalClientAccessGrantsClear,
		q.PrincipalMfaEmailPinsClear,
		q.PrincipalMfaTrustedDevicesClear,
		q.PrincipalResetApprovalRequestsClear,
	} {
		if err := del(ctx, p.ID); err != nil {
			return err
		}
	}
	if _, err := q.SessionDeleteByPrincipal(ctx, p.ID); err != nil {
		return err
	}
	if _, err := q.AccessTokenDeleteByPrincipal(ctx, p.ID); err != nil {
		return err
	}
	if err := q.PrincipalDelete(ctx, p.ID); err != nil {
		return err
	}
	if err := authcache.NotifyPrincipal(ctx, tx.Inner(), string(p.ID)); err != nil {
		return err
	}
	// A deleted principal's tokens should stop resolving on their own (the
	// version endpoint 404s once the row is gone), but bump anyway so any
	// already-cached "still valid" entry doesn't survive the local TTL.
	r.bumpVersion(ctx, p.ID, time.Now().UTC())
	return nil
}

// rowToPrincipal projects the flat schema row onto the Principal aggregate.
// A type or scope value that isn't one of the known constants (junk written
// before write-boundary validation existed, or a hand-edited row) is a
// loud read error — never round-tripped as-is and never coerced to a
// default, per the X-06 ruling. The row id is logged so the bad row can be
// found and fixed without a debugger.
func rowToPrincipal(row dbq.IamPrincipal) (*Principal, error) {
	typ, ok := ParseType(row.Type)
	if !ok {
		slog.Error("principal row has unrecognised type", "id", row.ID, "type", row.Type)
		return nil, usecase.Internal("CORRUPT_PRINCIPAL_TYPE",
			fmt.Sprintf("principal %s has an unrecognised type", row.ID), nil)
	}
	p := Principal{
		ID:                       row.ID,
		Type:                     typ,
		ClientID:                 ids.PtrOf[ids.ClientID](ids.StringPtr(row.ClientID)),
		ApplicationID:            ids.PtrOf[ids.ApplicationID](ids.StringPtr(row.ApplicationID)),
		Name:                     row.Name,
		Active:                   row.Active,
		ServiceAccountID:         row.ServiceAccountID,
		AllApplications:          row.AllApplications,
		Synthetic:                row.Synthetic,
		CreatedAt:                row.CreatedAt,
		UpdatedAt:                row.UpdatedAt,
		SessionsValidAfter:       row.SessionsValidAfter,
		Roles:                    []serviceaccount.RoleAssignment{},
		AssignedClients:          []ids.ClientID{},
		AccessibleApplicationIDs: []ids.ApplicationID{},
	}
	if row.Scope != nil {
		scope, ok := ParseScope(*row.Scope)
		if !ok {
			slog.Error("principal row has unrecognised scope", "id", row.ID, "scope", *row.Scope)
			return nil, usecase.Internal("CORRUPT_PRINCIPAL_SCOPE",
				fmt.Sprintf("principal %s has an unrecognised scope", row.ID), nil)
		}
		p.Scope = scope
	} else {
		p.Scope = ScopeClient
	}
	if p.Type == TypeUser && row.Email != nil {
		p.UserIdentity = &UserIdentity{
			Email:                    *row.Email,
			ExternalID:               row.ExternalIdpID,
			Provider:                 row.IdpType,
			PasswordHash:             row.PasswordHash,
			LastLoginAt:              row.LastLoginAt,
			DevClientSecretRef:       row.DevClientSecretRef,
			DevClientSecretUpdatedAt: row.DevClientSecretUpdatedAt,
		}
	}
	if row.ExternalIdpID != nil {
		providerID := ""
		if row.IdpType != nil {
			providerID = *row.IdpType
		}
		p.ExternalIdentity = &ExternalIdentity{
			ProviderID: providerID,
			ExternalID: *row.ExternalIdpID,
		}
	}
	return &p, nil
}

func domainOf(email string) string {
	at := strings.IndexByte(email, '@')
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return email[at+1:]
}
