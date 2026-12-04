//go:build integration

package api

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

const permClientStateView = "platform:application-service:client-state:view"

type fixture struct {
	s                  *State
	ownID, otherID     string
	own, other         string
	active, suspended  string // clients entitled to own
	disabled, deleted  string // a disabled entitlement; an entitlement of a deleted client
	otherOnly          string // a client entitled only to the other application
	activeIdent, sIden string
}

func setup(t *testing.T) fixture {
	t.Helper()
	pool := testpg.Pool(t)
	ctx := context.Background()
	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	f := fixture{
		ownID: tsid.Generate(tsid.Application), otherID: tsid.Generate(tsid.Application),
		own: "lco" + sfx, other: "lcx" + sfx,
		active: tsid.Generate(tsid.Client), suspended: tsid.Generate(tsid.Client),
		disabled: tsid.Generate(tsid.Client), deleted: tsid.Generate(tsid.Client),
		otherOnly:   tsid.Generate(tsid.Client),
		activeIdent: "act" + sfx, sIden: "sus" + sfx,
	}
	for _, a := range [][2]string{{f.ownID, f.own}, {f.otherID, f.other}} {
		_, err := pool.Exec(ctx, `INSERT INTO app_applications (id, code, name) VALUES ($1, $2, $2)`, a[0], a[1])
		require.NoError(t, err)
	}
	for _, c := range [][3]string{
		{f.active, f.activeIdent, "ACTIVE"},
		{f.suspended, f.sIden, "SUSPENDED"},
		{f.disabled, "dis" + sfx, "INACTIVE"},
		{f.otherOnly, "oth" + sfx, "ACTIVE"},
	} {
		_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier, status, status_reason)
			VALUES ($1, 'A name', $2, $3, 'a reason that must not leak')`, c[0], c[1], c[2])
		require.NoError(t, err)
	}
	entitle := func(app, clientID string, enabled bool) {
		_, err := pool.Exec(ctx, `INSERT INTO app_client_configs (id, application_id, client_id, enabled) VALUES ($1, $2, $3, $4)`,
			tsid.Generate(tsid.AppClientConfig), app, clientID, enabled)
		require.NoError(t, err)
	}
	entitle(f.ownID, f.active, true)
	entitle(f.ownID, f.suspended, true)
	entitle(f.ownID, f.disabled, false)
	entitle(f.ownID, f.deleted, true) // no tnt_clients row: the client was deleted
	entitle(f.otherID, f.otherOnly, true)
	_, err := pool.Exec(ctx, `INSERT INTO app_client_lifecycle_revisions (application_id, client_id, revision, changed_at)
		VALUES ($1, $2, 42, NOW())`, f.ownID, f.suspended)
	require.NoError(t, err)
	f.s = &State{Apps: application.NewRepository(pool), States: clientlifecycle.NewReader(pool)}
	return f
}

func svcCtx(appID string, perms ...string) context.Context {
	return auth.WithContext(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_svc", Scope: auth.ScopeAnchor, PrincipalType: auth.PrincipalTypeService,
		Permissions: perms, Applications: []string{appID},
	})
}

func TestClientStates_ServiceAccountReadsItsOwnApplication(t *testing.T) {
	f := setup(t)
	ctx := svcCtx(f.ownID, permClientStateView)

	l, err := f.s.list(ctx, &listInput{AppCode: f.own})
	require.NoError(t, err)
	byID := map[string]ClientStateResponse{}
	var order []string
	for _, it := range l.Body.Items {
		byID[it.ClientID] = it
		order = append(order, it.ClientID)
	}
	assert.ElementsMatch(t, []string{f.active, f.suspended, f.disabled}, order,
		"every entitled client that exists, disabled included; not the deleted one, not another application's")
	assert.IsIncreasing(t, order, "ordered by client id")

	a := byID[f.active]
	assert.Equal(t, f.activeIdent, a.Identifier)
	assert.Equal(t, "ACTIVE", a.Status)
	assert.True(t, a.Enabled)
	assert.False(t, a.EntitledAt.IsZero())
	assert.Equal(t, int64(0), a.Revision, "a pair whose answer never changed answers 0")
	assert.Equal(t, "SUSPENDED", byID[f.suspended].Status)
	assert.Equal(t, int64(42), byID[f.suspended].Revision)
	assert.Equal(t, "INACTIVE", byID[f.disabled].Status)
	assert.False(t, byID[f.disabled].Enabled)

	one, err := f.s.get(ctx, &getInput{AppCode: f.own, ClientID: f.suspended})
	require.NoError(t, err)
	assert.Equal(t, byID[f.suspended], one.Body)

	for label, id := range map[string]string{
		"deleted client": f.deleted, "another application's client": f.otherOnly, "unknown": "clt_0000000000000",
	} {
		t.Run(label, func(t *testing.T) {
			_, err := f.s.get(ctx, &getInput{AppCode: f.own, ClientID: id})
			testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "CLIENT_STATE_NOT_FOUND")
		})
	}
}

func TestClientStates_RefusedOutsideTheApplication(t *testing.T) {
	f := setup(t)

	t.Run("another application's code", func(t *testing.T) {
		ctx := svcCtx(f.ownID, permClientStateView)
		_, err := f.s.list(ctx, &listInput{AppCode: f.other})
		testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FORBIDDEN")
		_, err = f.s.get(ctx, &getInput{AppCode: f.other, ClientID: f.otherOnly})
		testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FORBIDDEN")
	})

	t.Run("without the permission", func(t *testing.T) {
		ctx := svcCtx(f.ownID, "platform:application-service:application:view")
		_, err := f.s.list(ctx, &listInput{AppCode: f.own})
		require.Error(t, err)
		assert.Equal(t, usecase.KindAuthorization, usecase.AsError(err).Kind)
	})

	t.Run("an unknown application", func(t *testing.T) {
		ctx := svcCtx(f.ownID, permClientStateView)
		_, err := f.s.list(ctx, &listInput{AppCode: "no-such-app"})
		testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Application_NOT_FOUND")
	})

	t.Run("below anchor tier, only the clients the caller may act for", func(t *testing.T) {
		ctx := auth.WithContext(context.Background(), &auth.AuthContext{
			PrincipalID: "prn_c", Scope: auth.ScopeClient, Clients: []string{f.active},
			Permissions: []string{permClientStateView}, Applications: []string{f.ownID},
		})
		l, err := f.s.list(ctx, &listInput{AppCode: f.own})
		require.NoError(t, err)
		require.Len(t, l.Body.Items, 1)
		assert.Equal(t, f.active, l.Body.Items[0].ClientID)
		_, err = f.s.get(ctx, &getInput{AppCode: f.own, ClientID: f.suspended})
		testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "CLIENT_STATE_NOT_FOUND")
	})

	t.Run("an all-applications operator reads any application", func(t *testing.T) {
		ctx := auth.WithContext(context.Background(), &auth.AuthContext{
			PrincipalID: "prn_op", Scope: auth.ScopeAnchor, AllApplications: true,
			Permissions: []string{"platform:*:*:*"}, PrincipalType: auth.PrincipalTypeUser,
		})
		l, err := f.s.list(ctx, &listInput{AppCode: f.other})
		require.NoError(t, err)
		require.Len(t, l.Body.Items, 1)
		assert.Equal(t, f.otherOnly, l.Body.Items[0].ClientID)
	})
}
