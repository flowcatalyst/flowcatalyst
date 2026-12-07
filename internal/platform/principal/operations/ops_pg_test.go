//go:build integration

package operations_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordhash"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	clientops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/client/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	roleops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/operations"
	sharedauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// runAuthorized drives op through the full use-case envelope (Validate →
// Authorize → Execute → atomic commit) as an anchor principal — the common case
// for these tests, which exercise validation, invariants, and persistence
// rather than authorization itself (the resource-scope denial tests use a
// narrower principal directly). It mirrors how the HTTP handler runs the
// operation.
func runAuthorized[C any, E usecase.DomainEvent](
	uow *usecasepgx.UnitOfWork, op usecaseop.Operation[C, E], cmd C,
) (E, error) {
	return usecaseop.Run(testpg.AnchorCtx(), uow, op, cmd, testpg.TestEC())
}

// NOTE: the API layer's email-domain scope derivation (deriveUserScope) is not
// exercised here — the CreateUser OPERATION takes the scope verbatim; the
// derivation lives in principal/api and has its own unit tests
// (api/create_user_test.go).

// mustCreateUser seeds a user through the public operation — the production
// path. Emails are hand-unique per test (unique index on iam_principals.email,
// and the fixture never truncates), so tests own their rows.
func mustCreateUser(t *testing.T, repo *principal.Repository, uow *usecasepgx.UnitOfWork, email, scope string, clientID *string) operations.UserCreated {
	t.Helper()
	ev, err := runAuthorized(uow, operations.CreateUser(repo),
		operations.CreateCommand{Email: email, Scope: scope, ClientID: clientID})
	require.NoError(t, err)
	return ev
}

// mustCreateRole seeds a role (name = "appCode:roleName") for the ops that
// validate role existence (assign_roles, sync_idp_roles).
func mustCreateRole(t *testing.T, uow *usecasepgx.UnitOfWork, appCode, roleName string) string {
	t.Helper()
	testpg.EnsureApplication(t, appCode)
	ev, err := runAuthorized(uow, roleops.CreateRole(role.NewRepository(testpg.Pool(t))),
		roleops.CreateCommand{ApplicationCode: appCode, RoleName: roleName, DisplayName: appCode + " " + roleName})
	require.NoError(t, err)
	return ev.Name
}

// mustCreateClient seeds a tnt_clients row for the client-existence checks in
// grant_client_access / set_client_association.
func mustCreateClient(t *testing.T, uow *usecasepgx.UnitOfWork, name, identifier string) string {
	t.Helper()
	ev, err := runAuthorized(uow, clientops.CreateClient(client.NewRepository(testpg.Pool(t))),
		clientops.CreateCommand{Name: name, Identifier: identifier})
	require.NoError(t, err)
	return ev.ClientID
}

// mustCreateApplication seeds an (active-by-default) application for
// assign_application_access.
func mustCreateApplication(t *testing.T, uow *usecasepgx.UnitOfWork, code, name string) string {
	t.Helper()
	ev, err := runAuthorized(uow, appops.CreateApplication(application.NewRepository(testpg.Pool(t))),
		appops.CreateCommand{Code: code, Name: name})
	require.NoError(t, err)
	return ev.ApplicationID
}

// seedPrincipalDirect persists a hand-built principal row through the repo's
// bootstrap seam (externally-managed tx via WrapTxForBootstrap) — the same
// seam production uses for the linked SERVICE principal in
// serviceaccount/operations.CreateServiceAccountWithCredentials. Used only for
// row shapes no public principal operation can mint (SERVICE principals,
// OIDC-federated users, a USER with no email) so the guard-rail error paths
// are reachable.
func seedPrincipalDirect(t *testing.T, p *principal.Principal) {
	t.Helper()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	tx, err := testpg.Pool(t).Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	require.NoError(t, repo.Persist(ctx, p, usecasepgx.WrapTxForBootstrap(tx)))
	require.NoError(t, tx.Commit(ctx))
}

// seedServicePrincipal seeds a SERVICE-type principal for the NOT_A_USER /
// NOT_USER guards. saID is hand-unique (unique index on service_account_id;
// there is no FK, so no iam_service_accounts row is needed).
func seedServicePrincipal(t *testing.T, saID, name string) *principal.Principal {
	t.Helper()
	p := principal.NewService(saID, name)
	seedPrincipalDirect(t, p)
	return p
}

// roleSources maps role name → assignment source on a reloaded principal —
// order-insensitive (iam_principal_roles hydration orders by assigned_at,
// which ties within a single op's batch).
func roleSources(p *principal.Principal) map[string]string {
	out := make(map[string]string, len(p.Roles))
	for _, ra := range p.Roles {
		src := ""
		if ra.AssignmentSource != nil {
			src = *ra.AssignmentSource
		}
		out[ra.Role.String()] = src
	}
	return out
}

// ── CreateUser ────────────────────────────────────────────────────────────

func TestCreateUser_HappyPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	// Full shape: mixed-case + padded email must normalise, name must trim,
	// password must land as a verifiable hash (never plaintext).
	ev, err := runAuthorized(uow, operations.CreateUser(repo), operations.CreateCommand{
		Email:    "  PRN-Create-Happy@Example.COM  ",
		Name:     new("  Jane Doe  "),
		Scope:    "ANCHOR",
		Password: new("s3cret-pass!"),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, ev.UserID)
	assert.Equal(t, "prn-create-happy@example.com", ev.Email, "email is lower-cased + trimmed")

	got, err := repo.FindByID(ctx, ev.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, principal.TypeUser, got.Type)
	assert.Equal(t, principal.ScopeAnchor, got.Scope)
	assert.True(t, got.Active)
	assert.Equal(t, "Jane Doe", got.Name, "name is trimmed")
	assert.False(t, got.AllApplications, "new users start with no application access; access is an explicit grant")
	assert.Empty(t, got.Roles)
	require.NotNil(t, got.UserIdentity)
	assert.Equal(t, "prn-create-happy@example.com", got.UserIdentity.Email)
	require.NotNil(t, got.UserIdentity.Provider)
	assert.Equal(t, "INTERNAL", *got.UserIdentity.Provider, "users without an IDP default to INTERNAL")
	require.NotNil(t, got.UserIdentity.PasswordHash)
	assert.NoError(t, passwordhash.Verify("s3cret-pass!", *got.UserIdentity.PasswordHash))

	// Minimal shape: no name → name falls back to the email (DisplayName).
	minimal := mustCreateUser(t, repo, uow, "prn-create-min@example.com", "ANCHOR", nil)
	gotMin, err := repo.FindByID(ctx, minimal.UserID)
	require.NoError(t, err)
	require.NotNil(t, gotMin)
	assert.Equal(t, "prn-create-min@example.com", gotMin.Name)
	assert.Nil(t, gotMin.UserIdentity.PasswordHash)
}

func TestCreateUser_OIDCAndClientScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	// IDPType OIDC: password hash is discarded (IDP owns credentials) and the
	// provider is recorded.
	ev0, err := runAuthorized(uow, operations.CreateUser(repo), operations.CreateCommand{
		Email:    "prn-create-oidc@example.com",
		Scope:    "ANCHOR",
		Password: new("ignored-password1"),
		IDPType:  new("OIDC"),
	})
	require.NoError(t, err)
	got, err := repo.FindByID(ctx, ev0.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotNil(t, got.UserIdentity)
	assert.Nil(t, got.UserIdentity.PasswordHash, "OIDC users must not keep a local password hash")
	require.NotNil(t, got.UserIdentity.Provider)
	assert.Equal(t, "OIDC", *got.UserIdentity.Provider)

	// CLIENT scope stores the home client. Existence of the client is NOT
	// validated by the operation (source: create.go) — a dummy id suffices.
	clientID := "clt_homedummy01"
	ev := mustCreateUser(t, repo, uow, "prn-create-client@example.com", "CLIENT", &clientID)
	gotC, err := repo.FindByID(ctx, ev.UserID)
	require.NoError(t, err)
	require.NotNil(t, gotC)
	assert.Equal(t, principal.ScopeClient, gotC.Scope)
	require.NotNil(t, gotC.ClientID)
	assert.Equal(t, clientID, string(*gotC.ClientID))
}

func TestCreateUser_Validation(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	cases := []struct {
		name string
		cmd  operations.CreateCommand
		code string
	}{
		{"empty email", operations.CreateCommand{Scope: "ANCHOR"}, "EMAIL_REQUIRED"},
		{"whitespace email", operations.CreateCommand{Email: "   ", Scope: "ANCHOR"}, "EMAIL_REQUIRED"},
		{"no at-sign", operations.CreateCommand{Email: "plainaddress", Scope: "ANCHOR"}, "INVALID_EMAIL"},
		{"no tld", operations.CreateCommand{Email: "user@host", Scope: "ANCHOR"}, "INVALID_EMAIL"},
		{"empty scope", operations.CreateCommand{Email: "prn-val@example.com"}, "INVALID_SCOPE"},
		{"unknown scope", operations.CreateCommand{Email: "prn-val@example.com", Scope: "GLOBAL"}, "INVALID_SCOPE"},
		{"client scope without client", operations.CreateCommand{Email: "prn-val@example.com", Scope: "CLIENT"}, "CLIENT_REQUIRED"},
		{"partner scope without client", operations.CreateCommand{Email: "prn-val@example.com", Scope: "PARTNER"}, "CLIENT_REQUIRED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.CreateUser(repo), tc.cmd)
			testpg.RequireUsecaseError(t, err, usecase.KindValidation, tc.code)
		})
	}
}

// Conflict is pinned by seeding through the operation itself; the second
// create uses a case+whitespace variant to prove the conflict check runs on
// the normalised email.
func TestCreateUser_DuplicateEmail_Conflict(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	mustCreateUser(t, repo, uow, "prn-create-dup@example.com", "ANCHOR", nil)

	_, err := runAuthorized(uow, operations.CreateUser(repo),
		operations.CreateCommand{Email: " PRN-CREATE-DUP@EXAMPLE.COM ", Scope: "ANCHOR"})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, "EMAIL_EXISTS")
}

// ── UpdateUser ────────────────────────────────────────────────────────────

func TestUpdateUser_HappyPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	seeded := mustCreateUser(t, repo, uow, "prn-update-happy@example.com", "ANCHOR", nil)

	// Same email in a different case is accepted as a stable identity
	// assertion (PUT-a-full-object support), not a change.
	ev, err := runAuthorized(uow, operations.UpdateUser(repo), operations.UpdateCommand{
		ID:     seeded.UserID,
		Name:   new("  Renamed User  "),
		Active: new(false),
		Email:  new("PRN-UPDATE-HAPPY@example.com"),
	})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, ev.UserID)
	assert.Equal(t, "Renamed User", ev.Name)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "Renamed User", got.Name)
	assert.False(t, got.Active)
	assert.Equal(t, "prn-update-happy@example.com", got.UserIdentity.Email, "email unchanged")
}

func TestUpdateUser_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	seeded := mustCreateUser(t, repo, uow, "prn-update-err@example.com", "ANCHOR", nil)

	cases := []struct {
		name string
		cmd  operations.UpdateCommand
		kind usecase.Kind
		code string
	}{
		{"missing id", operations.UpdateCommand{Name: new("X")}, usecase.KindValidation, "ID_REQUIRED"},
		{"blank name", operations.UpdateCommand{ID: "prn_doesnotexist1", Name: new("  ")}, usecase.KindValidation, "NAME_REQUIRED"},
		{"unknown id", operations.UpdateCommand{ID: "prn_doesnotexist1", Name: new("X")}, usecase.KindNotFound, "Principal_NOT_FOUND"},
		{"email change refused", operations.UpdateCommand{ID: seeded.UserID, Email: new("other@example.com")}, usecase.KindValidation, "EMAIL_IMMUTABLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.UpdateUser(repo), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

// ── Activate / Deactivate ─────────────────────────────────────────────────

func TestActivateDeactivateUser_RoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	seeded := mustCreateUser(t, repo, uow, "prn-actdeact@example.com", "ANCHOR", nil)

	deact, err := runAuthorized(uow, operations.DeactivateUser(repo),
		operations.DeactivateCommand{ID: seeded.UserID})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, deact.UserID)
	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Active)

	act, err := runAuthorized(uow, operations.ActivateUser(repo),
		operations.ActivateCommand{ID: seeded.UserID})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, act.UserID)
	got, err = repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, got.Active)
}

func TestActivateUser_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	_, err := runAuthorized(uow, operations.ActivateUser(repo),
		operations.ActivateCommand{})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "ID_REQUIRED")

	_, err = runAuthorized(uow, operations.ActivateUser(repo),
		operations.ActivateCommand{ID: "prn_doesnotexist1"})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Principal_NOT_FOUND")
}

func TestDeactivateUser_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	_, err := runAuthorized(uow, operations.DeactivateUser(repo),
		operations.DeactivateCommand{})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "ID_REQUIRED")

	_, err = runAuthorized(uow, operations.DeactivateUser(repo),
		operations.DeactivateCommand{ID: "prn_doesnotexist1"})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Principal_NOT_FOUND")
}

// ── Delete ────────────────────────────────────────────────────────────────

func TestDeleteUser_HappyPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	seeded := mustCreateUser(t, repo, uow, "prn-delete@example.com", "ANCHOR", nil)

	ev, err := runAuthorized(uow, operations.DeleteUser(repo),
		operations.DeleteCommand{ID: seeded.UserID})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, ev.UserID)
	assert.Equal(t, "prn-delete@example.com", ev.Email)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	assert.Nil(t, got, "deleted principal must be gone")
}

func TestDeleteUser_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	_, err := runAuthorized(uow, operations.DeleteUser(repo),
		operations.DeleteCommand{})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "ID_REQUIRED")

	_, err = runAuthorized(uow, operations.DeleteUser(repo),
		operations.DeleteCommand{ID: "prn_doesnotexist1"})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Principal_NOT_FOUND")
}

// ── AssignRoles ───────────────────────────────────────────────────────────

func TestAssignRoles_HappyPathAndReplace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	roles := role.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	viewer := mustCreateRole(t, uow, "prnasgn", "viewer")
	editor := mustCreateRole(t, uow, "prnasgn", "editor")
	seeded := mustCreateUser(t, repo, uow, "prn-asgnroles@example.com", "ANCHOR", nil)

	ev, err := runAuthorized(uow, operations.AssignRoles(repo, roles),
		operations.AssignRolesCommand{UserID: seeded.UserID, Roles: []string{viewer, editor}})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, ev.UserID)
	assert.Equal(t, []string{viewer, editor}, ev.Roles)
	assert.ElementsMatch(t, []string{viewer, editor}, ev.Added)
	assert.Empty(t, ev.Removed)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{
		viewer: "ADMIN_ASSIGNED",
		editor: "ADMIN_ASSIGNED",
	}, roleSources(got), "assignments land in iam_principal_roles with ADMIN_ASSIGNED source")

	// Reassign replaces the whole set: dropping viewer must show in Removed
	// and on reload.
	second, err := runAuthorized(uow, operations.AssignRoles(repo, roles),
		operations.AssignRolesCommand{UserID: seeded.UserID, Roles: []string{editor}})
	require.NoError(t, err)
	assert.Empty(t, second.Added)
	assert.Equal(t, []string{viewer}, second.Removed)

	got, err = repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{editor: "ADMIN_ASSIGNED"}, roleSources(got))
}

func TestAssignRoles_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	roles := role.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	user := mustCreateUser(t, repo, uow, "prn-asgnroles-err@example.com", "ANCHOR", nil)
	svc := seedServicePrincipal(t, "sa_prnasgnerr01", "prn-asgnroles-svc")

	cases := []struct {
		name string
		cmd  operations.AssignRolesCommand
		kind usecase.Kind
		code string
	}{
		{"missing user id", operations.AssignRolesCommand{Roles: []string{"x"}}, usecase.KindValidation, "USER_ID_REQUIRED"},
		{"unknown user", operations.AssignRolesCommand{UserID: "prn_doesnotexist1"}, usecase.KindNotFound, "User_NOT_FOUND"},
		{"service principal", operations.AssignRolesCommand{UserID: svc.ID, Roles: []string{"x"}}, usecase.KindBusinessRule, "NOT_A_USER"},
		{"unknown role", operations.AssignRolesCommand{UserID: user.UserID, Roles: []string{"prnasgn:doesnotexist"}}, usecase.KindValidation, "ROLE_NOT_FOUND"},
		{"malformed role (F18)", operations.AssignRolesCommand{UserID: user.UserID, Roles: []string{"prnasgn: doesnotexist"}}, usecase.KindValidation, "INVALID_ROLE_NAME"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.AssignRoles(repo, roles), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

// ── AssignApplicationAccess (326772d: allApplications flag + id list) ─────

func TestAssignApplicationAccess_HappyPath_AllApplicationsFlag(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	apps := application.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	app1 := mustCreateApplication(t, uow, "prnappa1", "Prn App A1")
	app2 := mustCreateApplication(t, uow, "prnappa2", "Prn App A2")
	seeded := mustCreateUser(t, repo, uow, "prn-appaccess@example.com", "ANCHOR", nil)

	// 1. Restrict: ids + AllApplications=false. New users start with no
	// application access (pinned in the create test); this binds two.
	ev, err := runAuthorized(uow, operations.AssignApplicationAccess(repo, apps),
		operations.AssignApplicationAccessCommand{
			UserID:          seeded.UserID,
			ApplicationIDs:  []string{app1, app2},
			AllApplications: new(false),
		})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, ev.UserID)
	assert.Equal(t, []string{app1, app2}, ev.ApplicationIDs)
	assert.ElementsMatch(t, []string{app1, app2}, ev.Added)
	assert.Empty(t, ev.Removed)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.ElementsMatch(t, []string{app1, app2}, ids.Strings(got.AccessibleApplicationIDs),
		"junction rewritten from the id list")
	assert.False(t, got.AllApplications, "explicit false is stored on iam_principals (326772d)")

	// 2. Nil AllApplications leaves the stored flag unchanged; the id list is
	// still replaced wholesale.
	second, err := runAuthorized(uow, operations.AssignApplicationAccess(repo, apps),
		operations.AssignApplicationAccessCommand{
			UserID:         seeded.UserID,
			ApplicationIDs: []string{app1},
		})
	require.NoError(t, err)
	assert.Equal(t, []string{app2}, second.Removed)

	got, err = repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, []string{app1}, ids.Strings(got.AccessibleApplicationIDs))
	assert.False(t, got.AllApplications, "nil flag must not touch the stored value (326772d)")

	// 3. Back to unrestricted: empty list + AllApplications=true.
	_, err = runAuthorized(uow, operations.AssignApplicationAccess(repo, apps),
		operations.AssignApplicationAccessCommand{
			UserID:          seeded.UserID,
			ApplicationIDs:  []string{},
			AllApplications: new(true),
		})
	require.NoError(t, err)

	got, err = repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Empty(t, got.AccessibleApplicationIDs)
	assert.True(t, got.AllApplications)
}

func TestAssignApplicationAccess_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	apps := application.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	user := mustCreateUser(t, repo, uow, "prn-appaccess-err@example.com", "ANCHOR", nil)

	inactiveApp := mustCreateApplication(t, uow, "prnappinact", "Prn App Inactive")
	_, err := runAuthorized(uow, appops.DeactivateApplication(apps),
		appops.DeactivateCommand{ID: inactiveApp})
	require.NoError(t, err)

	cases := []struct {
		name string
		cmd  operations.AssignApplicationAccessCommand
		kind usecase.Kind
		code string
	}{
		{"missing user id", operations.AssignApplicationAccessCommand{}, usecase.KindValidation, "USER_ID_REQUIRED"},
		{"unknown user", operations.AssignApplicationAccessCommand{UserID: "prn_doesnotexist1"}, usecase.KindNotFound, "User_NOT_FOUND"},
		{"unknown application", operations.AssignApplicationAccessCommand{UserID: user.UserID, ApplicationIDs: []string{"app_doesnotexist"}}, usecase.KindValidation, "APPLICATION_NOT_FOUND"},
		{"inactive application", operations.AssignApplicationAccessCommand{UserID: user.UserID, ApplicationIDs: []string{inactiveApp}}, usecase.KindBusinessRule, "APPLICATION_INACTIVE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.AssignApplicationAccess(repo, apps), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

// Service-account principals carry the same per-application scope as users, so
// AssignApplicationAccess must confine them too (the admin-UI path that lets an
// anchor restrict a standalone, all-applications service account to specific
// apps). Previously this returned NOT_A_USER, which surfaced in the UI as "only
// all applications is allowed".
func TestAssignApplicationAccess_ServiceAccount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	apps := application.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	app1 := mustCreateApplication(t, uow, "prnsvcappa1", "Prn Svc App A1")
	svc := seedServicePrincipal(t, "sa_prnsvcappa01", "prn-svc-appaccess")

	// Confine the (anchor, all-applications) service account to one app.
	_, err := runAuthorized(uow, operations.AssignApplicationAccess(repo, apps),
		operations.AssignApplicationAccessCommand{
			UserID:          svc.ID,
			ApplicationIDs:  []string{app1},
			AllApplications: new(false),
		})
	require.NoError(t, err)

	got, err := repo.FindByID(ctx, svc.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, []string{app1}, ids.Strings(got.AccessibleApplicationIDs), "service account confined to the id list")
	assert.False(t, got.AllApplications, "all-applications flag cleared on the service principal")
}

// ── GrantClientAccess / RevokeClientAccess ────────────────────────────────

func TestGrantRevokeClientAccess_RoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	clients := client.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	clientID := mustCreateClient(t, uow, "Prn Grant RT", "prn-grant-rt")
	partner := mustCreateUser(t, repo, uow, "prn-grantrt@example.com", "PARTNER", &clientID)

	granted, err := runAuthorized(uow, operations.GrantClientAccess(repo, clients, grants),
		operations.GrantClientAccessCommand{UserID: partner.UserID, ClientID: clientID})
	require.NoError(t, err)
	assert.Equal(t, partner.UserID, granted.UserID)
	assert.Equal(t, clientID, granted.ClientID)

	grant, err := grants.FindByPrincipalAndClient(ctx, partner.UserID, ids.ClientID(clientID))
	require.NoError(t, err)
	require.NotNil(t, grant)
	assert.Equal(t, testpg.TestEC().PrincipalID, string(grant.GrantedBy))

	reloaded, err := repo.FindByID(ctx, partner.UserID)
	require.NoError(t, err)
	require.NotNil(t, reloaded)
	assert.Equal(t, []string{clientID}, ids.Strings(reloaded.AssignedClients), "grant hydrates onto the principal")

	// Granting twice is refused.
	_, err = runAuthorized(uow, operations.GrantClientAccess(repo, clients, grants),
		operations.GrantClientAccessCommand{UserID: partner.UserID, ClientID: clientID})
	testpg.RequireUsecaseError(t, err, usecase.KindBusinessRule, "GRANT_EXISTS")

	// Revoke → gone on reload, and a second revoke is a NotFound.
	revoked, err := runAuthorized(uow, operations.RevokeClientAccess(repo, grants),
		operations.RevokeClientAccessCommand{UserID: partner.UserID, ClientID: clientID})
	require.NoError(t, err)
	assert.Equal(t, clientID, revoked.ClientID)

	grant, err = grants.FindByPrincipalAndClient(ctx, partner.UserID, ids.ClientID(clientID))
	require.NoError(t, err)
	assert.Nil(t, grant)

	reloaded, err = repo.FindByID(ctx, partner.UserID)
	require.NoError(t, err)
	require.NotNil(t, reloaded)
	assert.Empty(t, reloaded.AssignedClients)

	_, err = runAuthorized(uow, operations.RevokeClientAccess(repo, grants),
		operations.RevokeClientAccessCommand{UserID: partner.UserID, ClientID: clientID})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Grant_NOT_FOUND")
}

func TestGrantClientAccess_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	clients := client.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	homeID := "clt_homedummy03"
	partner := mustCreateUser(t, repo, uow, "prn-grant-err@example.com", "PARTNER", &homeID)
	anchor := mustCreateUser(t, repo, uow, "prn-grant-anchor@example.com", "ANCHOR", nil)
	svc := seedServicePrincipal(t, "sa_prngranterr1", "prn-grant-svc")

	cases := []struct {
		name string
		cmd  operations.GrantClientAccessCommand
		kind usecase.Kind
		code string
	}{
		{"missing user id", operations.GrantClientAccessCommand{ClientID: "clt_doesnotexist1"}, usecase.KindValidation, "USER_ID_REQUIRED"},
		{"missing client id", operations.GrantClientAccessCommand{UserID: partner.UserID}, usecase.KindValidation, "CLIENT_ID_REQUIRED"},
		{"unknown user", operations.GrantClientAccessCommand{UserID: "prn_doesnotexist1", ClientID: "clt_doesnotexist1"}, usecase.KindNotFound, "User_NOT_FOUND"},
		{"service principal", operations.GrantClientAccessCommand{UserID: svc.ID, ClientID: "clt_doesnotexist1"}, usecase.KindBusinessRule, "NOT_A_USER"},
		{"anchor scope", operations.GrantClientAccessCommand{UserID: anchor.UserID, ClientID: "clt_doesnotexist1"}, usecase.KindBusinessRule, "NOT_PARTNER_SCOPE"},
		{"unknown client", operations.GrantClientAccessCommand{UserID: partner.UserID, ClientID: "clt_doesnotexist1"}, usecase.KindNotFound, "Client_NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.GrantClientAccess(repo, clients, grants), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

func TestRevokeClientAccess_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	svc := seedServicePrincipal(t, "sa_prnrevokeerr", "prn-revoke-svc")

	cases := []struct {
		name string
		cmd  operations.RevokeClientAccessCommand
		kind usecase.Kind
		code string
	}{
		{"missing user id", operations.RevokeClientAccessCommand{ClientID: "clt_doesnotexist1"}, usecase.KindValidation, "USER_ID_REQUIRED"},
		{"missing client id", operations.RevokeClientAccessCommand{UserID: "prn_doesnotexist1"}, usecase.KindValidation, "CLIENT_ID_REQUIRED"},
		{"unknown user", operations.RevokeClientAccessCommand{UserID: "prn_doesnotexist1", ClientID: "clt_doesnotexist1"}, usecase.KindNotFound, "User_NOT_FOUND"},
		{"service principal", operations.RevokeClientAccessCommand{UserID: svc.ID, ClientID: "clt_doesnotexist1"}, usecase.KindBusinessRule, "NOT_A_USER"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.RevokeClientAccess(repo, grants), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

// ── SetClientAssociation ──────────────────────────────────────────────────

// The "*" wildcard promotes to ANCHOR regardless of mode (no mode needed) and
// clears the home client.
func TestSetClientAssociation_AnchorWildcard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	clients := client.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	homeID := "clt_homedummy04"
	seeded := mustCreateUser(t, repo, uow, "prn-assoc-anchor@example.com", "CLIENT", &homeID)

	ev, err := runAuthorized(uow, operations.SetClientAssociation(repo, clients, grants),
		operations.SetClientAssociationCommand{UserID: seeded.UserID, ClientID: "*"})
	require.NoError(t, err)
	assert.Equal(t, seeded.UserID, ev.UserID)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, principal.ScopeAnchor, got.Scope)
	assert.Nil(t, got.ClientID)
}

func TestSetClientAssociation_ChangeClient(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	clients := client.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	homeID := "clt_homedummy05"
	newClient := mustCreateClient(t, uow, "Prn Assoc Change", "prn-assoc-change")
	seeded := mustCreateUser(t, repo, uow, "prn-assoc-change@example.com", "CLIENT", &homeID)

	_, err := runAuthorized(uow, operations.SetClientAssociation(repo, clients, grants),
		operations.SetClientAssociationCommand{
			UserID:   seeded.UserID,
			ClientID: newClient,
			Mode:     operations.ModeChangeClient,
		})
	require.NoError(t, err)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, principal.ScopeClient, got.Scope, "CHANGE_CLIENT keeps CLIENT scope")
	require.NotNil(t, got.ClientID)
	assert.Equal(t, newClient, string(*got.ClientID))
	assert.Empty(t, got.AssignedClients, "no partner grants on a home-client change")
}

func TestSetClientAssociation_ToPartner_PreservesOldHomeAsGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	clients := client.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	oldHome := mustCreateClient(t, uow, "Prn Assoc Partner A", "prn-assoc-partner-a")
	newClient := mustCreateClient(t, uow, "Prn Assoc Partner B", "prn-assoc-partner-b")
	seeded := mustCreateUser(t, repo, uow, "prn-assoc-partner@example.com", "CLIENT", &oldHome)

	_, err := runAuthorized(uow, operations.SetClientAssociation(repo, clients, grants),
		operations.SetClientAssociationCommand{
			UserID:   seeded.UserID,
			ClientID: newClient,
			Mode:     operations.ModeToPartner,
		})
	require.NoError(t, err)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, principal.ScopePartner, got.Scope)
	assert.Nil(t, got.ClientID, "partner users have no home client")
	assert.ElementsMatch(t, []string{oldHome, newClient}, ids.Strings(got.AssignedClients),
		"old home client is preserved as an access grant alongside the new one")

	oldGrant, err := grants.FindByPrincipalAndClient(ctx, seeded.UserID, ids.ClientID(oldHome))
	require.NoError(t, err)
	require.NotNil(t, oldGrant)
	assert.Equal(t, testpg.TestEC().PrincipalID, string(oldGrant.GrantedBy))
}

func TestSetClientAssociation_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	clients := client.NewRepository(testpg.Pool(t))
	grants := principal.NewClientAccessGrantRepo(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	user := mustCreateUser(t, repo, uow, "prn-assoc-err@example.com", "ANCHOR", nil)
	svc := seedServicePrincipal(t, "sa_prnassocerr1", "prn-assoc-svc")

	cases := []struct {
		name string
		cmd  operations.SetClientAssociationCommand
		kind usecase.Kind
		code string
	}{
		{"missing user id", operations.SetClientAssociationCommand{ClientID: "*"}, usecase.KindValidation, "USER_ID_REQUIRED"},
		{"missing client id", operations.SetClientAssociationCommand{UserID: user.UserID}, usecase.KindValidation, "CLIENT_ID_REQUIRED"},
		{"unknown user", operations.SetClientAssociationCommand{UserID: "prn_doesnotexist1", ClientID: "*"}, usecase.KindNotFound, "User_NOT_FOUND"},
		{"service principal", operations.SetClientAssociationCommand{UserID: svc.ID, ClientID: "*"}, usecase.KindBusinessRule, "NOT_A_USER"},
		{"specific client without mode", operations.SetClientAssociationCommand{UserID: user.UserID, ClientID: "clt_doesnotexist1"}, usecase.KindValidation, "MODE_REQUIRED"},
		{"unknown client change", operations.SetClientAssociationCommand{UserID: user.UserID, ClientID: "clt_doesnotexist1", Mode: operations.ModeChangeClient}, usecase.KindNotFound, "Client_NOT_FOUND"},
		{"unknown client to-partner", operations.SetClientAssociationCommand{UserID: user.UserID, ClientID: "clt_doesnotexist1", Mode: operations.ModeToPartner}, usecase.KindNotFound, "Client_NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.SetClientAssociation(repo, clients, grants), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

// ── ResetPassword ─────────────────────────────────────────────────────────

func TestResetPassword_HappyPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	created, err := runAuthorized(uow, operations.CreateUser(repo), operations.CreateCommand{
		Email:    "prn-resetpw@example.com",
		Scope:    "ANCHOR",
		Password: new("original-pass-99"),
	})
	require.NoError(t, err)
	userID := created.UserID

	before, err := repo.FindByID(ctx, userID)
	require.NoError(t, err)
	require.NotNil(t, before.UserIdentity.PasswordHash)
	oldHash := *before.UserIdentity.PasswordHash

	reset, err := runAuthorized(uow, operations.ResetPassword(repo),
		operations.ResetPasswordCommand{ID: userID, NewPassword: "brand-new-pw-1234"})
	require.NoError(t, err)
	assert.Equal(t, userID, reset.UserID)

	after, err := repo.FindByID(ctx, userID)
	require.NoError(t, err)
	require.NotNil(t, after.UserIdentity.PasswordHash)
	newHash := *after.UserIdentity.PasswordHash
	assert.NotEqual(t, oldHash, newHash, "hash must change")
	assert.NoError(t, passwordhash.Verify("brand-new-pw-1234", newHash))
	assert.Error(t, passwordhash.Verify("original-pass-99", newHash), "old password no longer verifies")
}

// The strict password policy rejects identity-derived passwords everywhere
// the platform sets one: create with password == email, and reset likewise.
// The relaxed SDK path stays fully permissive by owner decision — external
// applications own their own password rules.
func TestPasswordPolicy_IdentityRejectedStrict_AllowedRelaxed(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	// Create with password == email: rejected up front.
	_, err := runAuthorized(uow, operations.CreateUser(repo), operations.CreateCommand{
		Email:    "prn-pwpolicy@example.com",
		Scope:    "ANCHOR",
		Password: new("prn-pwpolicy@example.com"),
	})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "PASSWORD_CONTAINS_IDENTITY")

	// Same user without a password, then strict reset to their email: rejected.
	seeded := mustCreateUser(t, repo, uow, "prn-pwpolicy@example.com", "ANCHOR", nil)
	_, err = runAuthorized(uow, operations.ResetPassword(repo), operations.ResetPasswordCommand{
		ID:          seeded.UserID,
		NewPassword: "prn-pwpolicy@example.com",
	})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "PASSWORD_CONTAINS_IDENTITY")

	// A common password is rejected on the strict path too.
	_, err = runAuthorized(uow, operations.ResetPassword(repo), operations.ResetPasswordCommand{
		ID:          seeded.UserID,
		NewPassword: "sunshine",
	})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "PASSWORD_TOO_COMMON")

	// Relaxed (SDK) path: the very same identity password is accepted.
	_, err = runAuthorized(uow, operations.ResetPassword(repo), operations.ResetPasswordCommand{
		ID:                        seeded.UserID,
		NewPassword:               "prn-pwpolicy@example.com",
		EnforcePasswordComplexity: new(false),
	})
	require.NoError(t, err)
}

// EnforcePasswordComplexity=false relaxes the minimum length to 2 — the
// caller owns its own password rules.
func TestResetPassword_RelaxedComplexity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	seeded := mustCreateUser(t, repo, uow, "prn-resetpw-relaxed@example.com", "ANCHOR", nil)

	_, err := runAuthorized(uow, operations.ResetPassword(repo), operations.ResetPasswordCommand{
		ID:                        seeded.UserID,
		NewPassword:               "ab",
		EnforcePasswordComplexity: new(false),
	})
	require.NoError(t, err)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got.UserIdentity.PasswordHash)
	assert.NoError(t, passwordhash.Verify("ab", *got.UserIdentity.PasswordHash))
}

func TestResetPassword_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	svc := seedServicePrincipal(t, "sa_prnresetperr", "prn-resetpw-svc")

	cases := []struct {
		name string
		cmd  operations.ResetPasswordCommand
		kind usecase.Kind
		code string
	}{
		{"missing id", operations.ResetPasswordCommand{NewPassword: "longenough99"}, usecase.KindValidation, "ID_REQUIRED"},
		{"strict default rejects 7 chars", operations.ResetPasswordCommand{ID: "prn_doesnotexist1", NewPassword: "seven77"}, usecase.KindValidation, "PASSWORD_TOO_SHORT"},
		{"relaxed still rejects 1 char", operations.ResetPasswordCommand{ID: "prn_doesnotexist1", NewPassword: "a", EnforcePasswordComplexity: new(false)}, usecase.KindValidation, "PASSWORD_TOO_SHORT"},
		{"unknown id", operations.ResetPasswordCommand{ID: "prn_doesnotexist1", NewPassword: "longenough99"}, usecase.KindNotFound, "Principal_NOT_FOUND"},
		// NOT_A_USER is a Conflict here (not BusinessRule like the other ops) —
		// pinned from reset_password.go.
		{"service principal", operations.ResetPasswordCommand{ID: svc.ID, NewPassword: "longenough99"}, usecase.KindConflict, "NOT_A_USER"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.ResetPassword(repo), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}

// ── SendPasswordReset ─────────────────────────────────────────────────────

// recordingEmailer is a test-local PasswordResetEmailer: SendPasswordReset's
// only side effect is the SendResetEmail call, so the fake records it (or
// fails on demand). No token row is minted by the operation itself — that is
// the emailer implementation's job.
type recordingEmailer struct {
	err   error
	calls []struct {
		principalID string
		email       string
		reset2FA    bool
	}
}

func (f *recordingEmailer) SendResetEmail(_ context.Context, p *principal.Principal, reset2FA bool) error {
	if f.err != nil {
		return f.err
	}
	email := ""
	if p.UserIdentity != nil {
		email = p.UserIdentity.Email
	}
	f.calls = append(f.calls, struct {
		principalID string
		email       string
		reset2FA    bool
	}{string(p.ID), email, reset2FA})
	return nil
}

func TestSendPasswordReset_HappyPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	seeded := mustCreateUser(t, repo, uow, "prn-sendreset@example.com", "ANCHOR", nil)

	fake := &recordingEmailer{}
	err := operations.SendPasswordReset(ctx, repo, fake,
		operations.SendPasswordResetCommand{ID: seeded.UserID, Reset2FA: true}, testpg.TestEC())
	require.NoError(t, err)

	require.Len(t, fake.calls, 1)
	assert.Equal(t, string(seeded.UserID), fake.calls[0].principalID)
	assert.Equal(t, "prn-sendreset@example.com", fake.calls[0].email)
	assert.True(t, fake.calls[0].reset2FA, "reset2fa flag is plumbed through to the emailer")
}

func TestSendPasswordReset_Errors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()

	svc := seedServicePrincipal(t, "sa_prnsendreset", "prn-sendreset-svc")

	// OIDC-federated user: only the auth subsystem's federated provisioning
	// sets external_idp_id, so seed via the bootstrap-persist seam.
	oidcUser := principal.NewUser("prn-sendreset-oidc@example.com", principal.ScopeAnchor)
	oidcUser.ExternalIdentity = &principal.ExternalIdentity{ProviderID: "ms-entra", ExternalID: "ext-oidc-1"}
	seedPrincipalDirect(t, oidcUser)

	// USER row with an empty email — unreachable through CreateUser
	// (EMAIL_REQUIRED), seeded directly to pin the NO_EMAIL guard.
	noEmailUser := principal.NewUser("", principal.ScopeAnchor)
	seedPrincipalDirect(t, noEmailUser)

	fake := &recordingEmailer{}

	t.Run("missing id", func(t *testing.T) {
		t.Parallel()
		err := operations.SendPasswordReset(ctx, repo, fake, operations.SendPasswordResetCommand{}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "ID_REQUIRED")
	})
	t.Run("emailer not configured", func(t *testing.T) {
		t.Parallel()
		err := operations.SendPasswordReset(ctx, repo, nil,
			operations.SendPasswordResetCommand{ID: "prn_doesnotexist1"}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindInternal, "EMAILER_NOT_CONFIGURED")
	})
	t.Run("unknown id", func(t *testing.T) {
		t.Parallel()
		err := operations.SendPasswordReset(ctx, repo, fake,
			operations.SendPasswordResetCommand{ID: "prn_doesnotexist1"}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Principal_NOT_FOUND")
	})
	t.Run("service principal", func(t *testing.T) {
		t.Parallel()
		err := operations.SendPasswordReset(ctx, repo, fake,
			operations.SendPasswordResetCommand{ID: svc.ID}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "NOT_USER")
	})
	t.Run("oidc-federated user", func(t *testing.T) {
		t.Parallel()
		err := operations.SendPasswordReset(ctx, repo, fake,
			operations.SendPasswordResetCommand{ID: oidcUser.ID}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "OIDC_USER")
	})
	t.Run("no email on file", func(t *testing.T) {
		t.Parallel()
		err := operations.SendPasswordReset(ctx, repo, fake,
			operations.SendPasswordResetCommand{ID: noEmailUser.ID}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "NO_EMAIL")
	})
	t.Run("emailer failure surfaces as internal", func(t *testing.T) {
		t.Parallel()
		failUser := mustCreateUser(t, repo, uow, "prn-sendreset-fail@example.com", "ANCHOR", nil)
		failing := &recordingEmailer{err: assert.AnError}
		err := operations.SendPasswordReset(ctx, repo, failing,
			operations.SendPasswordResetCommand{ID: failUser.UserID}, ec)
		testpg.RequireUsecaseError(t, err, usecase.KindInternal, "EMAILER")
	})
}

// ── SyncPrincipals (SDK app-scoped sync) ──────────────────────────────────

// All SDK_SYNC role assignments in this package are created by THIS test only:
// RemoveUnlisted strips SDK_SYNC assignments db-wide from any USER whose email
// is absent from the payload, so spreading SDK_SYNC seeds across parallel
// tests would make the Deactivated rollup (and other tests' role asserts)
// racy. Keeping every SDK_SYNC write inside one sequential test makes the
// counts deterministic.
func TestSyncPrincipals_UpsertMergeAndRemoveUnlisted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	roles := role.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()

	// Every role the application's sync names must exist: a name that is not
	// a role is skipped, not assigned (F15).
	admin := mustCreateRole(t, uow, "prnsync", "admin")
	mustCreateRole(t, uow, "prnsync", "viewer")
	mustCreateRole(t, uow, "prnsync", "editor")
	existing := mustCreateUser(t, repo, uow, "prn-sync-existing@example.com", "ANCHOR", nil)
	_, err := runAuthorized(uow, operations.AssignRoles(repo, roles),
		operations.AssignRolesCommand{UserID: existing.UserID, Roles: []string{admin}})
	require.NoError(t, err)

	// First sync: one update (merge) + one create. Role names and the new
	// email arrive mixed-case to pin the lower-casing.
	first, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "prnsync",
		Principals: []operations.SyncPrincipalInput{
			{Email: "prn-sync-existing@example.com", Name: "Existing Renamed", Roles: []string{"PRNSYNC:VIEWER"}, Active: true},
			{Email: "Prn-Sync-NEW@Example.com", Name: "Fresh User", Roles: []string{"prnsync:editor"}, Active: true},
		},
	}, ec)
	require.NoError(t, err)
	ev := first
	assert.Equal(t, "prnsync", ev.ApplicationCode)
	assert.Equal(t, uint32(1), ev.Created)
	assert.Equal(t, uint32(1), ev.Updated)
	assert.Equal(t, uint32(0), ev.Deactivated)
	assert.Equal(t, []string{"prn-sync-existing@example.com", "prn-sync-new@example.com"}, ev.SyncedEmails)

	gotExisting, err := repo.FindByID(ctx, existing.UserID)
	require.NoError(t, err)
	require.NotNil(t, gotExisting)
	assert.Equal(t, "Existing Renamed", gotExisting.Name)
	assert.Equal(t, map[string]string{
		admin:            "ADMIN_ASSIGNED",
		"prnsync:viewer": "SDK_SYNC",
	}, roleSources(gotExisting), "merge keeps non-SDK assignments and replaces the SDK set")

	gotNew, err := repo.FindByEmail(ctx, "prn-sync-new@example.com")
	require.NoError(t, err)
	require.NotNil(t, gotNew, "new principal is created under the lower-cased email")
	assert.Equal(t, principal.TypeUser, gotNew.Type)
	assert.Equal(t, principal.ScopeClient, gotNew.Scope, "sync-created principals are CLIENT-scoped users")
	assert.True(t, gotNew.Active)
	assert.Equal(t, "Fresh User", gotNew.Name)
	assert.Equal(t, map[string]string{"prnsync:editor": "SDK_SYNC"}, roleSources(gotNew))

	// Second sync with RemoveUnlisted: the new user is absent from the
	// payload, so its SDK_SYNC roles are stripped — the principal itself is
	// NOT deleted or deactivated.
	second, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "prnsync",
		Principals: []operations.SyncPrincipalInput{
			{Email: "prn-sync-existing@example.com", Name: "Existing Renamed", Roles: []string{"prnsync:viewer"}, Active: true},
		},
		RemoveUnlisted: true,
	}, ec)
	require.NoError(t, err)
	assert.Equal(t, uint32(0), second.Created)
	assert.Equal(t, uint32(1), second.Updated)
	assert.Equal(t, uint32(1), second.Deactivated)

	gotNew, err = repo.FindByEmail(ctx, "prn-sync-new@example.com")
	require.NoError(t, err)
	require.NotNil(t, gotNew, "RemoveUnlisted strips roles, it never deletes the principal")
	assert.True(t, gotNew.Active, "the principal row is not deactivated either")
	assert.Empty(t, gotNew.Roles)

	gotExisting, err = repo.FindByID(ctx, existing.UserID)
	require.NoError(t, err)
	require.NotNil(t, gotExisting)
	assert.Equal(t, map[string]string{
		admin:            "ADMIN_ASSIGNED",
		"prnsync:viewer": "SDK_SYNC",
	}, roleSources(gotExisting), "listed principal keeps both sets")
}

func TestSyncPrincipals_Validation(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	// Empty ApplicationCode is now allowed — the platform-level
	// POST /api/principals/sync calls the op with no app code.
	_, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil),
		operations.SyncPrincipalsCommand{
			Principals: []operations.SyncPrincipalInput{{Email: "prn-sync-noappcode@example.com", Name: "No App", Active: true}},
		}, testpg.TestEC())
	require.NoError(t, err)

	// An empty principal list is still rejected.
	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil),
		operations.SyncPrincipalsCommand{ApplicationCode: "prnsyncval"}, testpg.TestEC())
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "PRINCIPALS_REQUIRED")
}

// TestSyncPrincipals_RemoveUnlisted_NarrowedToApplication pins X-02(c)
// (docs/owner-rulings-todo.md #27): removeUnlisted strips only the SYNCING
// application's own SDK_SYNC roles (role names are app-prefixed "app:role",
// see role.New) — a principal holding only a DIFFERENT application's SDK_SYNC
// role must survive an unrelated application's sweep entirely (not merely
// keep that one role: it must not even be counted as deactivated).
func TestSyncPrincipals_RemoveUnlisted_NarrowedToApplication(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()

	// Seed a principal holding ONLY an app-A SDK_SYNC role (the role must
	// exist, or the sync skips it, F15).
	mustCreateRole(t, uow, "prnnarrowa", "viewer")
	_, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "prnnarrowa",
		Principals: []operations.SyncPrincipalInput{
			{Email: "prn-sync-narrowa@example.com", Name: "Narrow A", Roles: []string{"prnnarrowa:viewer"}, Active: true},
		},
	}, ec)
	require.NoError(t, err)

	// App B syncs a payload that never mentions the app-A principal, with
	// RemoveUnlisted set. Under the old (unnarrowed) sweep this stripped
	// every SDK_SYNC role on every unlisted principal system-wide, regardless
	// of which application it belonged to.
	swept, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "prnnarrowb",
		Principals:      []operations.SyncPrincipalInput{{Email: "prn-sync-narrowb-nobody@example.com", Name: "Nobody", Active: true}},
		RemoveUnlisted:  true,
	}, ec)
	require.NoError(t, err)
	assert.Equal(t, uint32(0), swept.Deactivated, "app B's sweep must not touch a principal holding only app A's SDK_SYNC role")

	got, err := repo.FindByEmail(ctx, "prn-sync-narrowa@example.com")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{"prnnarrowa:viewer": "SDK_SYNC"}, roleSources(got), "app A's role must survive app B's sweep")
}

// TestSyncPrincipals_PlatformScope_RemoveUnlisted_AnchorOnly pins X-02(d): a
// RemoveUnlisted sweep with no ApplicationCode (the platform-level
// POST /api/principals/sync shape) is refused for a non-anchor caller — that
// combination would strip SDK_SYNC roles for every application system-wide.
// A non-sweeping sync, or an application-scoped sweep, is unaffected.
func TestSyncPrincipals_PlatformScope_RemoveUnlisted_AnchorOnly(t *testing.T) {
	// Not parallel: the anchor's application-less sweep strips SDK_SYNC roles
	// from every principal in the database, so alongside the parallel tests it
	// rewrote their principals and deadlocked with them. Sequential tests run
	// before the parallel ones start.
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()

	nonAnchor := testpg.WithAuth(context.Background(), &sharedauth.AuthContext{
		PrincipalID: "prn_pnonanchor1",
		Scope:       sharedauth.ScopeClient,
		Permissions: []string{"platform:iam:user:manage"},
	})

	// Non-sweeping, application-less sync: unaffected.
	_, err := usecaseop.Run(nonAnchor, uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		Principals: []operations.SyncPrincipalInput{{Email: "prn-sync-panchor1@example.com", Name: "X", Active: true}},
	}, ec)
	require.NoError(t, err)

	// The SAME application-less shape with RemoveUnlisted is refused.
	_, err = usecaseop.Run(nonAnchor, uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		Principals:     []operations.SyncPrincipalInput{{Email: "prn-sync-panchor1@example.com", Name: "X", Active: true}},
		RemoveUnlisted: true,
	}, ec)
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "ANCHOR_REQUIRED_FOR_PLATFORM_SWEEP")

	// An application-scoped sweep (has ApplicationCode) is fine for non-anchor.
	_, err = usecaseop.Run(nonAnchor, uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "prnanchorapp",
		Principals:      []operations.SyncPrincipalInput{{Email: "prn-sync-panchor2@example.com", Name: "Y", Active: true}},
		RemoveUnlisted:  true,
	}, ec)
	require.NoError(t, err)

	// An anchor may sweep application-less too.
	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		Principals:     []operations.SyncPrincipalInput{{Email: "prn-sync-panchor1@example.com", Name: "X", Active: true}},
		RemoveUnlisted: true,
	}, ec)
	require.NoError(t, err)
}

// ── SyncIdpRoles ──────────────────────────────────────────────────────────

func TestSyncIdpRoles_HappyPathReplaceAndDedup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	roles := role.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	base := mustCreateRole(t, uow, "prnidp", "base")
	viewer := mustCreateRole(t, uow, "prnidp", "viewer")
	seeded := mustCreateUser(t, repo, uow, "prn-idpsync@example.com", "ANCHOR", nil)
	_, err := runAuthorized(uow, operations.AssignRoles(repo, roles),
		operations.AssignRolesCommand{UserID: seeded.UserID, Roles: []string{base}})
	require.NoError(t, err)

	// 1. Add an IDP role: the ADMIN_ASSIGNED one is preserved untouched.
	first, err := runAuthorized(uow, operations.SyncIdpRoles(repo, roles),
		operations.SyncIdpRolesCommand{UserID: seeded.UserID, PlatformRoles: []string{viewer}})
	require.NoError(t, err)
	assert.Equal(t, []string{base, viewer}, first.Roles, "preserved-then-appended order")
	assert.Equal(t, []string{viewer}, first.Added)
	assert.Empty(t, first.Removed)

	got, err := repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{
		base:   "ADMIN_ASSIGNED",
		viewer: "IDP_SYNC",
	}, roleSources(got))

	// 2. Empty set = the user lost every group upstream → only the IDP_SYNC
	// assignment is removed.
	second, err := runAuthorized(uow, operations.SyncIdpRoles(repo, roles),
		operations.SyncIdpRolesCommand{UserID: seeded.UserID, PlatformRoles: []string{}})
	require.NoError(t, err)
	assert.Empty(t, second.Added)
	assert.Equal(t, []string{viewer}, second.Removed)

	got, err = repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{base: "ADMIN_ASSIGNED"}, roleSources(got))

	// 3. Dedup: an incoming IDP role that already exists as a non-IDP
	// assignment is skipped — the ADMIN_ASSIGNED source survives.
	third, err := runAuthorized(uow, operations.SyncIdpRoles(repo, roles),
		operations.SyncIdpRolesCommand{UserID: seeded.UserID, PlatformRoles: []string{base}})
	require.NoError(t, err)
	assert.Empty(t, third.Added)
	assert.Empty(t, third.Removed)

	got, err = repo.FindByID(ctx, seeded.UserID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{base: "ADMIN_ASSIGNED"}, roleSources(got),
		"existing non-IDP assignment must not be re-sourced to IDP_SYNC")
}

func TestSyncIdpRoles_Errors(t *testing.T) {
	t.Parallel()
	repo := principal.NewRepository(testpg.Pool(t))
	roles := role.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	user := mustCreateUser(t, repo, uow, "prn-idpsync-err@example.com", "ANCHOR", nil)
	svc := seedServicePrincipal(t, "sa_prnidpsyncer", "prn-idpsync-svc")

	cases := []struct {
		name string
		cmd  operations.SyncIdpRolesCommand
		kind usecase.Kind
		code string
	}{
		{"missing user id", operations.SyncIdpRolesCommand{}, usecase.KindValidation, "USER_ID_REQUIRED"},
		{"unknown user", operations.SyncIdpRolesCommand{UserID: "prn_doesnotexist1"}, usecase.KindNotFound, "User_NOT_FOUND"},
		{"service principal", operations.SyncIdpRolesCommand{UserID: svc.ID}, usecase.KindBusinessRule, "NOT_A_USER"},
		{"unknown role", operations.SyncIdpRolesCommand{UserID: user.UserID, PlatformRoles: []string{"prnidp:doesnotexist"}}, usecase.KindValidation, "ROLE_NOT_FOUND"},
		{"malformed role (F18)", operations.SyncIdpRolesCommand{UserID: user.UserID, PlatformRoles: []string{"prnidp: doesnotexist"}}, usecase.KindValidation, "INVALID_ROLE_NAME"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := runAuthorized(uow, operations.SyncIdpRoles(repo, roles), tc.cmd)
			testpg.RequireUsecaseError(t, err, tc.kind, tc.code)
		})
	}
}
