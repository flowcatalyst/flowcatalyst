//go:build integration

package api_test

import (
	"context"
	"errors"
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
	principalapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	roleops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

type recordingInviteEmailer struct {
	sent   int
	minted int
}

func (r *recordingInviteEmailer) SendInviteRedirect(_ context.Context, _ *principal.Principal, _ *string) error {
	r.sent++
	return nil
}

func (r *recordingInviteEmailer) InviteLink(_ context.Context, _ *principal.Principal, _ *string) (string, error) {
	r.minted++
	return "https://platform.example.test/set-password?token=nope", nil
}

type recordingResetEmailer struct {
	sent int
}

func (r *recordingResetEmailer) SendResetEmail(_ context.Context, _ *principal.Principal, _ bool) error {
	r.sent++
	return nil
}

func TestSyntheticUser_LifecycleGuardrailsAndGeneratedPassword(t *testing.T) {
	pool := testpg.Pool(t)
	ctx := context.Background()

	uow := testpg.NewUoW(t)
	principalRepo := principal.NewRepository(pool)
	grantRepo := principal.NewClientAccessGrantRepo(pool)
	clientRepo := client.NewRepository(pool)
	appRepo := application.NewRepository(pool)
	roleRepo := role.NewRepository(pool)
	clientCfgRepo := application.NewClientConfigRepo(pool)

	inviteEmailer := &recordingInviteEmailer{}
	resetEmailer := &recordingResetEmailer{}

	state := &principalapi.State{
		Repo:            principalRepo,
		GrantRepo:       grantRepo,
		Roles:           roleRepo,
		Applications:    appRepo,
		ClientConfigs:   clientCfgRepo,
		Clients:         clientRepo,
		UoW:             uow,
		InviteEmailer:   inviteEmailer,
		PasswordEmailer: resetEmailer,
	}

	adminCtx := auth.WithContext(ctx, &auth.AuthContext{
		PrincipalID:     "prn_SUPERADMIN001",
		Scope:           "ANCHOR",
		Clients:         []string{"*"},
		Roles:           []string{"platform:super-admin"},
		Permissions:     []string{"platform:*:*:*"},
		AllApplications: true,
	})

	// Seed a test client, an app, a safe app role, and a platform role.
	clEv, err := usecaseop.Run(adminCtx, uow, clientops.CreateClient(clientRepo), clientops.CreateCommand{
		Name: "Smoke Test Client", Identifier: "smoke-test-client",
	}, testpg.TestEC())
	require.NoError(t, err)
	clientID := clEv.ClientID

	appEv, err := usecaseop.Run(adminCtx, uow, appops.CreateApplication(appRepo), appops.CreateCommand{
		Code: "smokeapp", Name: "Smoke App",
	}, testpg.TestEC())
	require.NoError(t, err)
	appID := appEv.ApplicationID

	_, err = usecaseop.Run(adminCtx, uow, roleops.CreateRole(roleRepo), roleops.CreateCommand{
		ApplicationCode: "smokeapp",
		RoleName:        "viewer",
		DisplayName:     "Viewer",
		Permissions:     []string{"smokeapp:items:view"},
	}, testpg.TestEC())
	require.NoError(t, err)

	// Ensure a platform app + role exists for the escalation-refusal assertion.
	if existingApp, _ := appRepo.FindByCode(ctx, "platform"); existingApp == nil {
		_, aerr := usecaseop.Run(adminCtx, uow, appops.CreateApplication(appRepo), appops.CreateCommand{
			Code: "platform", Name: "Platform",
		}, testpg.TestEC())
		require.NoError(t, aerr)
	}
	if existing, _ := roleRepo.FindByName(ctx, "platform:client-admin"); existing == nil {
		_, perr := usecaseop.Run(adminCtx, uow, roleops.CreateRole(roleRepo), roleops.CreateCommand{
			ApplicationCode: "platform",
			RoleName:        "client-admin",
			DisplayName:     "Client Admin",
			Permissions:     []string{"platform:iam:user:read"},
		}, testpg.TestEC())
		require.NoError(t, perr)
	}

	yes := true
	scopeClient := "CLIENT"
	scopeAnchor := "ANCHOR"

	// 1. Synthetic user cannot be created with ANCHOR scope.
	_, err = state.CreateDomainUser(adminCtx, principalapi.CreateUserRequest{
		Email:     "bad-anchor@smoke.example.test",
		Name:      "Bad Anchor",
		Scope:     &scopeAnchor,
		Synthetic: &yes,
	})
	require.Error(t, err)

	// 2. Create synthetic user without password → auto-generates strong password,
	//    returns it once, sends NO email and mints NO invite link.
	created, err := state.CreateDomainUser(adminCtx, principalapi.CreateUserRequest{
		Email:     "tester@smoke.example.test",
		Name:      "Smoke Tester",
		Scope:     &scopeClient,
		ClientID:  &clientID,
		Synthetic: &yes,
	})
	require.NoError(t, err)
	assert.True(t, created.Synthetic)
	require.NotNil(t, created.GeneratedPassword)
	assert.Len(t, *created.GeneratedPassword, 32)
	assert.Nil(t, created.InviteLink)
	assert.Equal(t, 0, inviteEmailer.sent)
	assert.Equal(t, 0, inviteEmailer.minted)

	// Stored password hash verifies against the returned generated password.
	stored, err := principalRepo.FindByID(ctx, ids.PrincipalID(created.ID))
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.True(t, stored.Synthetic)
	require.NotNil(t, stored.UserIdentity)
	require.NotNil(t, stored.UserIdentity.PasswordHash)
	require.NoError(t, passwordhash.Verify(*created.GeneratedPassword, *stored.UserIdentity.PasswordHash))

	// Subsequent GET must NEVER return GeneratedPassword.
	fetched, err := state.GetPrincipal(adminCtx, created.ID)
	require.NoError(t, err)
	assert.True(t, fetched.Synthetic)
	assert.Nil(t, fetched.GeneratedPassword)

	// 3. Assigning a safe application role succeeds; assigning a platform role is refused.
	_, err = state.AssignPrincipalRoles(adminCtx, created.ID, []string{"smokeapp:viewer"})
	require.NoError(t, err)

	_, err = state.AssignPrincipalRoles(adminCtx, created.ID, []string{"platform:client-admin"})
	require.Error(t, err)
	if ue, ok := errors.AsType[*usecase.Error](err); ok {
		assert.Equal(t, "SYNTHETIC_PLATFORM_ROLE_FORBIDDEN", ue.Code)
	}

	// 4. Granting specific app access succeeds; AllApplications=true is refused.
	_, err = state.AssignPrincipalApplicationAccess(adminCtx, created.ID, principalapi.AssignApplicationAccessRequest{
		ApplicationIDs: []string{appID},
	})
	require.NoError(t, err)

	_, err = state.AssignPrincipalApplicationAccess(adminCtx, created.ID, principalapi.AssignApplicationAccessRequest{
		ApplicationIDs:  []string{appID},
		AllApplications: &yes,
	})
	require.Error(t, err)
	if ue, ok := errors.AsType[*usecase.Error](err); ok {
		assert.Equal(t, "SYNTHETIC_ALL_APPLICATIONS_FORBIDDEN", ue.Code)
	}

	// 5. Promoting a synthetic user to ANCHOR is refused.
	_, err = state.SetPrincipalClientAssociation(adminCtx, created.ID, principalapi.ClientAssociationRequest{
		ClientID: "*",
	})
	require.Error(t, err)
	if ue, ok := errors.AsType[*usecase.Error](err); ok {
		assert.Equal(t, "SYNTHETIC_ANCHOR_FORBIDDEN", ue.Code)
	}

	// 6. Admin send-password-reset email is refused for synthetic users.
	err = state.SendPrincipalPasswordReset(adminCtx, created.ID)
	require.Error(t, err)
	assert.Equal(t, 0, resetEmailer.sent)

	// 7. Direct password reset with generatePassword:true rotates password and returns it once.
	rot, err := state.ResetPrincipalPassword(adminCtx, created.ID, principalapi.ResetPasswordRequest{
		GeneratePassword: &yes,
	})
	require.NoError(t, err)
	require.NotNil(t, rot.GeneratedPassword)
	assert.Len(t, *rot.GeneratedPassword, 32)
	assert.NotEqual(t, *created.GeneratedPassword, *rot.GeneratedPassword)

	storedAfter, err := principalRepo.FindByID(ctx, ids.PrincipalID(created.ID))
	require.NoError(t, err)
	require.NoError(t, passwordhash.Verify(*rot.GeneratedPassword, *storedAfter.UserIdentity.PasswordHash))

	// 8. List filtering by synthetic=true vs synthetic=false.
	realCreated, err := state.CreateDomainUser(adminCtx, principalapi.CreateUserRequest{
		Email:    "real-user@example.test",
		Name:     "Real User",
		Scope:    &scopeClient,
		ClientID: &clientID,
	})
	require.NoError(t, err)
	assert.False(t, realCreated.Synthetic)

	onlySyn, err := state.ListPrincipals(adminCtx, principalapi.ListQuery{Type: "USER", Synthetic: "true"})
	require.NoError(t, err)
	for _, p := range onlySyn.Principals {
		assert.True(t, p.Synthetic, "expected only synthetic users")
	}
	assert.GreaterOrEqual(t, onlySyn.Total, 1)

	onlyReal, err := state.ListPrincipals(adminCtx, principalapi.ListQuery{Type: "USER", Synthetic: "false"})
	require.NoError(t, err)
	for _, p := range onlyReal.Principals {
		assert.False(t, p.Synthetic, "expected only non-synthetic users")
	}
}
