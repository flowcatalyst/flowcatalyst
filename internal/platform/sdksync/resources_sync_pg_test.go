//go:build integration

package sdksync

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func newResourcesSyncState(t *testing.T) (*State, map[string]string) {
	t.Helper()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	apps := application.NewRepository(pool)
	ids := map[string]string{}
	for _, code := range []string{"resalpha", "resbeta"} {
		a, err := apps.FindByCode(t.Context(), code)
		require.NoError(t, err)
		if a == nil {
			_, err = usecaseop.Run(t.Context(), uow, appops.CreateApplication(apps), appops.CreateCommand{Code: code, Name: code}, testpg.TestEC())
			require.NoError(t, err)
			a, err = apps.FindByCode(t.Context(), code)
			require.NoError(t, err)
		}
		ids[code] = string(a.ID)
		_, err = pool.Exec(t.Context(), `DELETE FROM oauth_resources WHERE application_id = $1`, a.ID)
		require.NoError(t, err)
	}
	return &State{Apps: apps, Resources: oauthresource.NewRepository(pool), IssuerOrigin: "https://platform.example", UoW: uow}, ids
}

func resourceSA(ids ...string) *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID: "prn_svc", Scope: auth.ScopeAnchor, Applications: ids,
		Permissions: []string{"platform:application-service:resources:sync"}, PrincipalType: auth.PrincipalTypeService,
	}
}

func resourcesReq(app string, rs ...syncResourceRequest) *syncResourcesInput {
	return &syncResourcesInput{AppCode: app, Body: syncResourcesRequest{Resources: rs}}
}

func TestSyncResources_TheSetCanonicalisesRenamesAndDeletes(t *testing.T) {
	s, ids := newResourcesSyncState(t)
	ctx := ctxOf(resourceSA(ids["resalpha"]))
	mcp := syncResourceRequest{URI: "HTTPS://ResAlpha.Example:443/mcp", Name: "Alpha tools"}
	api := syncResourceRequest{URI: "https://resalpha.example/api", Name: "Alpha API"}

	out, err := s.syncResources(ctx, resourcesReq("resalpha", mcp, api))
	require.NoError(t, err)
	assert.Equal(t, SyncResultResponse{
		ApplicationCode: "resalpha", Created: 2,
		SyncedCodes: []string{"https://resalpha.example/mcp", "https://resalpha.example/api"},
	}, out.Body)
	r, err := s.Resources.FindByURI(ctx, "https://resalpha.example/mcp")
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, ids["resalpha"], r.ApplicationID)
	assert.Equal(t, "resalpha", r.ApplicationCode)

	// unchanged: nothing written
	out, err = s.syncResources(ctx, resourcesReq("resalpha", mcp, api))
	require.NoError(t, err)
	assert.Zero(t, out.Body.Created+out.Body.Updated+out.Body.Deleted)

	// renamed and unlisted: updated and deleted
	mcp.Name = "Alpha agent tools"
	out, err = s.syncResources(ctx, resourcesReq("resalpha", mcp))
	require.NoError(t, err)
	assert.Equal(t, uint32(1), out.Body.Updated)
	assert.Equal(t, uint32(1), out.Body.Deleted)
	gone, err := s.Resources.FindByURI(ctx, "https://resalpha.example/api")
	require.NoError(t, err)
	assert.Nil(t, gone)

	// the operator's list
	listed, err := s.listResources(ctxOf(&auth.AuthContext{
		PrincipalID: "prn_op", Scope: auth.ScopeAnchor, Permissions: []string{"platform:auth:oauth-client:view"},
	}), &listResourcesInput{ApplicationCode: "resalpha"})
	require.NoError(t, err)
	require.Len(t, listed.Body.Resources, 1)
	assert.Equal(t, "Alpha agent tools", listed.Body.Resources[0].Name)
}

func TestSyncResources_AURIBelongsToOneApplication(t *testing.T) {
	s, ids := newResourcesSyncState(t)
	_, err := s.syncResources(ctxOf(resourceSA(ids["resalpha"])), resourcesReq("resalpha",
		syncResourceRequest{URI: "https://shared.example/mcp", Name: "Alpha"}))
	require.NoError(t, err)

	other := syncResourceRequest{URI: "https://resbeta.example/mcp", Name: "Beta"}
	_, err = s.syncResources(ctxOf(resourceSA(ids["resbeta"])), resourcesReq("resbeta",
		other, syncResourceRequest{URI: "https://SHARED.example/mcp", Name: "Beta"}))
	ue := usecase.AsError(err)
	require.NotNil(t, ue, "err = %v", err)
	assert.Equal(t, "RESOURCE_TAKEN", ue.Code)
	assert.Equal(t, http.StatusConflict, httperror.Status(err))
	assert.Contains(t, ue.Message, "resalpha")
	// nothing written
	got, err := s.Resources.FindByURI(t.Context(), other.URI)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestSyncResources_Refusals(t *testing.T) {
	s, ids := newResourcesSyncState(t)
	ctx := ctxOf(resourceSA(ids["resalpha"]))
	ok := syncResourceRequest{URI: "https://resalpha.example/mcp", Name: "Alpha"}
	for want, req := range map[string]*syncResourcesInput{
		"RESOURCE_URI_INVALID": resourcesReq("resalpha", syncResourceRequest{URI: "http://resalpha.example/mcp", Name: "A"}),
		"RESOURCE_DUPLICATE":   resourcesReq("resalpha", ok, syncResourceRequest{URI: "https://RESALPHA.example/mcp", Name: "B"}),
		"RESOURCE_INVALID":     resourcesReq("resalpha", syncResourceRequest{URI: ok.URI, Name: " "}),
		"RESOURCE_RESERVED":    resourcesReq("resalpha", syncResourceRequest{URI: "https://platform.example/mcp", Name: "A"}),
	} {
		_, err := s.syncResources(ctx, req)
		ue := usecase.AsError(err)
		require.NotNil(t, ue, "%s: err = %v", want, err)
		assert.Equal(t, want, ue.Code)
	}

	// another application's credential, and a credential without the permission
	_, err := s.syncResources(ctxOf(resourceSA(ids["resbeta"])), resourcesReq("resalpha", ok))
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	noPerm := resourceSA(ids["resalpha"])
	noPerm.Permissions = []string{"platform:application-service:meters:sync"}
	_, err = s.syncResources(ctxOf(noPerm), resourcesReq("resalpha", ok))
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	// the list is the operator's
	_, err = s.listResources(ctx, &listResourcesInput{})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
}
