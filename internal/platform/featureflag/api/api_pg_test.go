//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	featureflagapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	sdkclient "github.com/flowcatalyst/go-sdk/client"
	sdkflags "github.com/flowcatalyst/go-sdk/flags"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func newTestServer(t *testing.T, authFor func(r *http.Request) *auth.AuthContext) (*httptest.Server, *featureflag.Watcher) {
	t.Helper()
	httpcompat.Init()
	pool := testpg.Pool(t)
	watcher := featureflag.NewWatcher(pool, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go watcher.Run(ctx)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if ac := authFor(req); ac != nil {
				req = req.WithContext(auth.WithContext(req.Context(), ac))
			}
			next.ServeHTTP(w, req)
		})
	})
	humaAPI := humachi.New(r, apiroute.PlatformAPIConfig("Test", "dev"))
	featureflagapi.Register(humaAPI, &featureflagapi.State{
		Repo:              featureflag.NewRepository(pool),
		Watcher:           watcher,
		Apps:              application.NewRepository(pool),
		Clients:           client.NewRepository(pool),
		ClientConfigs:     application.NewClientConfigRepo(pool),
		UoW:               testpg.NewUoW(t),
		KeepaliveInterval: 5 * time.Second,
	})
	httpcompat.RelaxRequestBodies(humaAPI)

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, watcher
}

func TestEndToEndSyncSnapshotETagWatchAndOverrides(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)

	appID := ids.ApplicationID(testpg.EnsureApplication(t, "ff-e2e"))
	cltID := ids.NewClientID()
	_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier, status) VALUES ($1, 'Acme E2E', 'ff-e2e-acme', 'ACTIVE')`, string(cltID))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO app_client_configs (id, application_id, client_id, enabled) VALUES ($1, $2, $3, TRUE)`,
		tsid.Generate(tsid.AppClientConfig), string(appID), string(cltID))
	require.NoError(t, err)

	appSvc := &auth.AuthContext{
		PrincipalID:   "prn_e2e_app",
		PrincipalType: auth.PrincipalTypeService,
		Scope:         auth.ScopeAnchor,
		Applications:  []string{string(appID)},
		Permissions: []string{
			"platform:application-service:flags:sync",
			"platform:application-service:flags:read",
			"platform:application-service:flags:client-override",
		},
	}
	operator := &auth.AuthContext{
		PrincipalID:     "prn_e2e_op",
		PrincipalType:   auth.PrincipalTypeUser,
		Scope:           auth.ScopeAnchor,
		AllApplications: true,
		Permissions:     []string{"platform:admin:flags:view", "platform:admin:flags:manage"},
	}

	srv, _ := newTestServer(t, func(r *http.Request) *auth.AuthContext {
		if r.Header.Get("Authorization") == "Bearer op-token" {
			return operator
		}
		return appSvc
	})

	// Drive app surface with the real Go SDK flags client!
	sdkApp := sdkflags.New(sdkclient.New(srv.URL, sdkclient.WithToken("app-token")))

	syncRes, err := sdkApp.Sync(ctx, "ff-e2e", &sdkflags.SyncFlagsRequest{
		Flags: []sdkflags.SyncFlagInput{
			{
				Key:            "handover.pin",
				ValueType:      sdkflags.ValueBool,
				DefaultValue:   false,
				Governance:     sdkflags.GovernanceClientManaged,
				ExposeToClient: true,
			},
			{
				Key:           "routing.solver",
				ValueType:     sdkflags.ValueEnum,
				AllowedValues: []string{"standard", "vroom"},
				DefaultValue:  "standard",
				Governance:    sdkflags.GovernanceOperatorsOnly,
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(2), syncRes.Created)
	assert.NotEmpty(t, syncRes.Revision)

	// Fetch snapshot -> 200 OK; second fetch with same revision -> 304 Not Modified!
	snap1, changed1, err := sdkApp.FetchSnapshot(ctx, "ff-e2e", "")
	require.NoError(t, err)
	require.True(t, changed1)
	require.NotNil(t, snap1)
	assert.Equal(t, syncRes.Revision, snap1.Revision)
	assert.Len(t, snap1.Flags, 2)

	snap2, changed2, err := sdkApp.FetchSnapshot(ctx, "ff-e2e", snap1.Revision)
	require.NoError(t, err)
	assert.False(t, changed2)
	assert.Nil(t, snap2)

	// Start SSE watch before mutating!
	watchCtx, cancelWatch := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWatch()
	revsCh := make(chan string, 4)
	watchErr := make(chan error, 1)
	go func() {
		watchErr <- sdkApp.Watch(watchCtx, "ff-e2e", func(rev string) {
			revsCh <- rev
		})
	}()

	// Initial SSE event delivers current revision.
	select {
	case initialRev := <-revsCh:
		assert.Equal(t, snap1.Revision, initialRev)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial SSE revision")
	}

	// Delegated app sets client override by client identifier with X-On-Behalf-Of.
	oboCtx := sdkclient.WithOnBehalfOf(ctx, "jane@acme.test")
	ov, err := sdkApp.SetClientOverride(oboCtx, "ff-e2e", "handover.pin", "ff-e2e-acme", &sdkflags.SetClientOverrideRequest{
		Value: true,
	})
	require.NoError(t, err)
	assert.Equal(t, true, ov.Value)
	assert.Equal(t, "ff-e2e-acme", ov.ClientIdentifier)

	// SSE watcher must receive the new revision promptly!
	var nextRev string
	select {
	case nextRev = <-revsCh:
		assert.NotEqual(t, snap1.Revision, nextRev)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SSE revision update after override write")
	}
	cancelWatch()
	require.NoError(t, <-watchErr)

	// Conditional snapshot fetch with old revision now returns 200 OK with the client override.
	snap3, changed3, err := sdkApp.FetchSnapshot(ctx, "ff-e2e", snap1.Revision)
	require.NoError(t, err)
	require.True(t, changed3)
	assert.Equal(t, nextRev, snap3.Revision)
	var found bool
	for _, f := range snap3.Flags {
		if f.Key == "handover.pin" {
			found = true
			ovEntry, ok := f.ClientOverrides[string(cltID)]
			require.True(t, ok)
			assert.Equal(t, "ff-e2e-acme", ovEntry.ClientIdentifier)
			assert.Equal(t, true, ovEntry.Value)
		}
	}
	assert.True(t, found)

	// Operator PATCH activates kill switch and GET /api/clients/{clientId}/flags reflects it.
	patchBody := bytes.NewBufferString(`{"killed":true}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, srv.URL+"/api/applications/ff-e2e/flags/handover.pin", patchBody)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer op-token")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// Operator reads cross-app client flags view.
	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/clients/ff-e2e-acme/flags", nil)
	require.NoError(t, err)
	req2.Header.Set("Authorization", "Bearer op-token")
	resp2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)
	defer resp2.Body.Close()
	assert.Equal(t, http.StatusOK, resp2.StatusCode)
	var clientFlags featureflagapi.ClientFlagListResponse
	require.NoError(t, json.NewDecoder(resp2.Body).Decode(&clientFlags))
	assert.Equal(t, "ff-e2e-acme", clientFlags.ClientIdentifier)
	require.Len(t, clientFlags.Items, 2)
	for _, it := range clientFlags.Items {
		if it.Key == "handover.pin" {
			assert.True(t, it.Killed)
			assert.Equal(t, false, it.EffectiveValue)
			assert.Equal(t, "KILLED", it.EffectiveReason)
		}
	}

	// Non-operator client enumeration protection: unknown client returns the same
	// 403 CLIENT_NOT_ENABLED_FOR_APPLICATION as an existing unenabled client.
	unenabledCltID := ids.NewClientID()
	_, err = pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier, status) VALUES ($1, 'Other Co', 'ff-e2e-other', 'ACTIVE')`, string(unenabledCltID))
	require.NoError(t, err)

	for _, clientRef := range []string{"ff-e2e-does-not-exist", "ff-e2e-other"} {
		putReq, err := http.NewRequestWithContext(ctx, http.MethodPut,
			srv.URL+"/api/applications/ff-e2e/flags/handover.pin/clients/"+clientRef,
			bytes.NewBufferString(`{"value":true}`))
		require.NoError(t, err)
		putReq.Header.Set("Content-Type", "application/json")
		putResp, err := http.DefaultClient.Do(putReq)
		require.NoError(t, err)
		var env struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.NewDecoder(putResp.Body).Decode(&env))
		putResp.Body.Close()
		assert.Equal(t, http.StatusForbidden, putResp.StatusCode, "clientRef=%s", clientRef)
		assert.Equal(t, "CLIENT_NOT_ENABLED_FOR_APPLICATION", env.Error, "clientRef=%s", clientRef)
	}
}
