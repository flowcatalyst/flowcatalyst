//go:build integration

package sdksync

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func newMetersSyncState(t *testing.T) (*State, map[string]string) {
	t.Helper()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	apps := application.NewRepository(pool)
	ids := map[string]string{}
	for _, code := range []string{"meteralpha", "meterbeta"} {
		a, err := apps.FindByCode(t.Context(), code)
		require.NoError(t, err)
		if a == nil {
			_, err = usecaseop.Run(t.Context(), uow, appops.CreateApplication(apps), appops.CreateCommand{Code: code, Name: code}, testpg.TestEC())
			require.NoError(t, err)
			a, err = apps.FindByCode(t.Context(), code)
			require.NoError(t, err)
		}
		ids[code] = string(a.ID)
		_, err = pool.Exec(t.Context(), `DELETE FROM usage_meters WHERE application_id = $1`, a.ID)
		require.NoError(t, err)
	}
	return &State{Apps: apps, Meters: meter.NewRepository(pool), UoW: uow}, ids
}

func meterSA(ids ...string) *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID: "prn_svc", Scope: auth.ScopeAnchor, Applications: ids,
		Permissions: []string{"platform:application-service:meters:sync"}, PrincipalType: auth.PrincipalTypeService,
	}
}

func metersReq(app string, meters ...syncMeterRequest) *syncMetersInput {
	return &syncMetersInput{AppCode: app, Body: syncMetersRequest{Meters: meters}}
}

func TestSyncMeters_TheSetRetiresAndRestores(t *testing.T) {
	s, ids := newMetersSyncState(t)
	ctx := ctxOf(meterSA(ids["meteralpha"]))
	shipped := syncMeterRequest{Code: "meteralpha:fulfilment:shipment:dispatched", Name: "Shipments", Unit: "count"}
	bytes := syncMeterRequest{Code: "meteralpha:storage:object:bytes-written", Name: "Bytes", Unit: "bytes"}

	out, err := s.syncMeters(ctx, metersReq("meteralpha", shipped, bytes))
	require.NoError(t, err)
	assert.Equal(t, SyncResultResponse{
		ApplicationCode: "meteralpha", Created: 2,
		SyncedCodes: []string{shipped.Code, bytes.Code},
	}, out.Body)

	// unchanged: nothing written
	out, err = s.syncMeters(ctx, metersReq("meteralpha", shipped, bytes))
	require.NoError(t, err)
	assert.Zero(t, out.Body.Created+out.Body.Updated+out.Body.Deleted)

	// one renamed, one unlisted: updated and retired, never deleted
	renamed := shipped
	renamed.Name = "Shipments dispatched"
	out, err = s.syncMeters(ctx, metersReq("meteralpha", renamed))
	require.NoError(t, err)
	assert.Equal(t, uint32(1), out.Body.Updated)
	assert.Equal(t, uint32(1), out.Body.Deleted)
	m, err := s.Meters.FindByCode(ctx, bytes.Code)
	require.NoError(t, err)
	require.NotNil(t, m)
	assert.True(t, m.Retired)
	assert.Equal(t, "storage", m.Subdomain)
	assert.Equal(t, ids["meteralpha"], m.ApplicationID)

	// listed again: restored
	out, err = s.syncMeters(ctx, metersReq("meteralpha", renamed, bytes))
	require.NoError(t, err)
	assert.Equal(t, uint32(1), out.Body.Updated)
	m, err = s.Meters.FindByCode(ctx, bytes.Code)
	require.NoError(t, err)
	assert.False(t, m.Retired)

	// the other application's meters are untouched by this one's empty sync
	_, err = s.syncMeters(ctxOf(meterSA(ids["meterbeta"])), metersReq("meterbeta",
		syncMeterRequest{Code: "meterbeta:a:b:c", Name: "C", Unit: "count"}))
	require.NoError(t, err)
	_, err = s.syncMeters(ctx, metersReq("meteralpha"))
	require.NoError(t, err)
	beta, err := s.Meters.FindByCode(ctx, "meterbeta:a:b:c")
	require.NoError(t, err)
	require.NotNil(t, beta)
	assert.False(t, beta.Retired)
}

func TestSyncMeters_AUnitNeverChanges(t *testing.T) {
	s, ids := newMetersSyncState(t)
	ctx := ctxOf(meterSA(ids["meteralpha"]))
	a := syncMeterRequest{Code: "meteralpha:storage:object:bytes-written", Name: "Bytes", Unit: "bytes"}
	b := syncMeterRequest{Code: "meteralpha:storage:object:read", Name: "Reads", Unit: "count"}
	_, err := s.syncMeters(ctx, metersReq("meteralpha", a))
	require.NoError(t, err)

	a.Unit = "kilobytes"
	_, err = s.syncMeters(ctx, metersReq("meteralpha", b, a))
	ue := usecase.AsError(err)
	require.NotNil(t, ue, "err = %v", err)
	assert.Equal(t, "METER_UNIT_CHANGED", ue.Code)
	assert.Equal(t, http.StatusConflict, httperror.Status(err))
	// nothing written: the new meter of the same request is not there
	got, err := s.Meters.FindByCode(ctx, b.Code)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestSyncMeters_Refusals(t *testing.T) {
	s, ids := newMetersSyncState(t)
	ctx := ctxOf(meterSA(ids["meteralpha"]))
	ok := syncMeterRequest{Code: "meteralpha:a:b:c", Name: "C", Unit: "count"}
	for want, req := range map[string]*syncMetersInput{
		"METER_CODE_INVALID": metersReq("meteralpha", syncMeterRequest{Code: "meteralpha:a:b", Name: "C", Unit: "count"}),
		"METER_NOT_OWNED":    metersReq("meteralpha", syncMeterRequest{Code: "meterbeta:a:b:c", Name: "C", Unit: "count"}),
		"METER_DUPLICATE":    metersReq("meteralpha", ok, ok),
		"METER_UNIT_INVALID": metersReq("meteralpha", syncMeterRequest{Code: "meteralpha:a:b:c", Name: "C", Unit: "Count"}),
		"METER_INVALID":      metersReq("meteralpha", syncMeterRequest{Code: "meteralpha:a:b:c", Name: " ", Unit: "count"}),
	} {
		_, err := s.syncMeters(ctx, req)
		ue := usecase.AsError(err)
		require.NotNil(t, ue, "%s: err = %v", want, err)
		assert.Equal(t, want, ue.Code)
	}

	// another application's credential, and a credential without the permission
	_, err := s.syncMeters(ctxOf(meterSA(ids["meterbeta"])), metersReq("meteralpha", ok))
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	noPerm := meterSA(ids["meteralpha"])
	noPerm.Permissions = []string{"platform:application-service:push:sync"}
	_, err = s.syncMeters(ctxOf(noPerm), metersReq("meteralpha", ok))
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	_, err = s.syncMeters(ctx, metersReq("nosuchapp", ok))
	assert.Equal(t, http.StatusNotFound, httperror.Status(err))
}
