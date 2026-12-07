//go:build integration

package operations_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordhash"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// bcryptHash mints a Laravel-style bcrypt ($2a$) hash — the format a migrated
// app ships and the login flow accepts (passwordhash.Verify) before re-encoding
// to native argon2id on first success.
func bcryptHash(t *testing.T, plaintext string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(plaintext), bcrypt.DefaultCost)
	require.NoError(t, err)
	return string(h)
}

// A synced principal carrying a passwordHash keeps that hash verbatim so the
// migrated user logs in with their existing password; a later hash-less sync
// must NOT wipe it; and a sync carrying a new hash leaves it too (F13).
func TestSyncPrincipals_PasswordHashCarry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()

	email := "prn-sync-pwhash@example.com"
	origHash := bcryptHash(t, "laravel-original-pw")

	// 1. New user created via sync with a pre-hashed credential.
	_, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "syncpw",
		Principals: []operations.SyncPrincipalInput{{
			Email: email, Name: "Synced User", Active: true, PasswordHash: new(origHash),
		}},
	}, ec)
	require.NoError(t, err)

	got, err := repo.FindByEmail(ctx, email)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotNil(t, got.UserIdentity.PasswordHash)
	assert.Equal(t, origHash, *got.UserIdentity.PasswordHash, "hash stored verbatim (not re-hashed)")
	assert.NoError(t, passwordhash.Verify("laravel-original-pw", *got.UserIdentity.PasswordHash),
		"the migrated password verifies at login")

	// 2. Re-sync the SAME user with NO hash (a roles-only sync) — must preserve.
	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "syncpw",
		Principals: []operations.SyncPrincipalInput{{
			Email: email, Name: "Synced User Renamed", Active: true,
		}},
	}, ec)
	require.NoError(t, err)

	got, err = repo.FindByEmail(ctx, email)
	require.NoError(t, err)
	require.NotNil(t, got.UserIdentity.PasswordHash)
	assert.Equal(t, origHash, *got.UserIdentity.PasswordHash, "hash-less sync must not wipe the password")
	assert.Equal(t, "Synced User Renamed", got.Name, "other fields still update")

	// 3. Re-sync with a NEW hash (F13, owner ruling 2026-09-25 as Java and
	// Rust): a sync never applies a hash to an existing user, whoever the
	// caller (an anchor here); the rest of the entry still applies.
	newHash := bcryptHash(t, "laravel-changed-pw")
	ignored, err := operations.PasswordHashesIgnored(ctx, repo, []operations.SyncPrincipalInput{
		{Email: "  PRN-Sync-PWHash@Example.com ", PasswordHash: new(newHash)},
		{Email: email, PasswordHash: new(newHash)},
		{Email: email},
		{Email: "prn-sync-pwhash-new@example.com", PasswordHash: new(newHash)},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{email}, ignored,
		"the existing user's email, normalised, once; a hash-less entry and a new user are not listed")

	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "syncpw",
		Principals: []operations.SyncPrincipalInput{{
			Email: email, Name: "Synced User Renamed Again", Active: true, PasswordHash: new(newHash),
		}},
	}, ec)
	require.NoError(t, err)

	got, err = repo.FindByEmail(ctx, email)
	require.NoError(t, err)
	require.NotNil(t, got.UserIdentity.PasswordHash)
	assert.Equal(t, origHash, *got.UserIdentity.PasswordHash, "a hash on the sync never replaces an existing user's")
	assert.NoError(t, passwordhash.Verify("laravel-original-pw", *got.UserIdentity.PasswordHash))
	assert.Equal(t, "Synced User Renamed Again", got.Name, "the rest of the entry applies")
}

// A synced user with no passwordHash at all stays password-less (the OIDC
// default) — unchanged from the pre-feature behaviour.
func TestSyncPrincipals_NoHash_StaysPasswordless(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := principal.NewRepository(testpg.Pool(t))
	uow := testpg.NewUoW(t)

	email := "prn-sync-nopw@example.com"
	_, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.SyncPrincipals(repo, role.NewRepository(testpg.Pool(t)), nil), operations.SyncPrincipalsCommand{
		ApplicationCode: "syncpw",
		Principals: []operations.SyncPrincipalInput{{
			Email: email, Name: "No Password", Active: true,
		}},
	}, testpg.TestEC())
	require.NoError(t, err)

	got, err := repo.FindByEmail(ctx, email)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotNil(t, got.UserIdentity)
	assert.Nil(t, got.UserIdentity.PasswordHash, "no hash supplied → no password (OIDC-style)")
}

// A principal the application's sync creates is given that application and no
// other; an existing principal's application access is left as it is, by the
// merge and by the removeUnlisted sweep alike. The platform-level sync (no
// application) creates users with no application at all.
func TestSyncPrincipals_GrantsTheSyncingApplicationToCreatedUsers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := principal.NewRepository(pool)
	roles := role.NewRepository(pool)
	uow := testpg.NewUoW(t)
	clerk := mustCreateRole(t, uow, "syncgrant", "clerk")
	appID := testpg.EnsureApplication(t, "syncgrant")
	otherApp := testpg.EnsureApplication(t, "syncgrantother")

	// An existing user restricted to another application.
	existing := mustCreateUser(t, repo, uow, "prn-syncgrant-existing@example.com", "ANCHOR", nil)
	_, err := runAuthorized(uow, operations.AssignApplicationAccess(repo, application.NewRepository(pool)),
		operations.AssignApplicationAccessCommand{UserID: existing.UserID, ApplicationIDs: []string{otherApp}, AllApplications: new(false)})
	require.NoError(t, err)

	sync := func(cmd operations.SyncPrincipalsCommand) {
		t.Helper()
		_, err := runAuthorized(uow, operations.SyncPrincipals(repo, roles, nil), cmd)
		require.NoError(t, err)
	}
	access := func(email string) (bool, []ids.ApplicationID) {
		t.Helper()
		p, err := repo.FindByEmail(ctx, email)
		require.NoError(t, err)
		require.NotNil(t, p, email)
		return p.AllApplications, p.AccessibleApplicationIDs
	}

	sync(operations.SyncPrincipalsCommand{
		ApplicationCode: "syncgrant", ApplicationID: appID,
		Principals: []operations.SyncPrincipalInput{
			{Email: "prn-syncgrant-new@example.com", Name: "New", Active: true, Roles: []string{clerk}},
			{Email: "prn-syncgrant-existing@example.com", Name: "Existing", Active: true, Roles: []string{clerk}},
		},
	})
	all, apps := access("prn-syncgrant-new@example.com")
	assert.False(t, all, "a synced user never gets all applications")
	assert.Equal(t, []ids.ApplicationID{ids.ApplicationID(appID)}, apps, "the created user gets the syncing application")
	all, apps = access("prn-syncgrant-existing@example.com")
	assert.False(t, all)
	assert.Equal(t, []ids.ApplicationID{ids.ApplicationID(otherApp)}, apps, "an existing user's access is not changed")

	// The sweep strips the existing user's SDK_SYNC role and leaves its access.
	sync(operations.SyncPrincipalsCommand{
		ApplicationCode: "syncgrant", ApplicationID: appID, RemoveUnlisted: true,
		Principals: []operations.SyncPrincipalInput{
			{Email: "prn-syncgrant-new@example.com", Name: "New", Active: true, Roles: []string{clerk}},
		},
	})
	p, err := repo.FindByEmail(ctx, "prn-syncgrant-existing@example.com")
	require.NoError(t, err)
	assert.Empty(t, p.Roles, "swept")
	assert.Equal(t, []ids.ApplicationID{ids.ApplicationID(otherApp)}, p.AccessibleApplicationIDs, "the sweep keeps the access")
	_, apps = access("prn-syncgrant-new@example.com")
	assert.Equal(t, []ids.ApplicationID{ids.ApplicationID(appID)}, apps, "a re-sync keeps the grant")

	// Platform-level sync: no application to grant.
	sync(operations.SyncPrincipalsCommand{
		Principals: []operations.SyncPrincipalInput{{Email: "prn-syncgrant-platform@example.com", Name: "Platform", Active: true}},
	})
	all, apps = access("prn-syncgrant-platform@example.com")
	assert.False(t, all)
	assert.Empty(t, apps)
}
