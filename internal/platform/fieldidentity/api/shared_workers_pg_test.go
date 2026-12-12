//go:build integration

package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestSharedWorkersPolicyAndWorkerLifecycle(t *testing.T) {
	f := newFixture(t, hasher(t))
	pool := testpg.Pool(t)

	// 1. Authorization: client admin and application service account cannot enable or disable.
	clientAdmin := callerCtx([]string{f.clientID}, allFieldPerms, nil, true)
	appSA := callerCtx([]string{f.clientID}, allFieldPerms, []string{f.appA}, false)
	for _, ctx := range []context.Context{clientAdmin, appSA} {
		_, err := f.s.enableSharedWorkers(ctx, &enableSharedWorkersInput{
			ClientID: f.clientID, AppCode: f.codeA,
			Body: EnableFieldSharedWorkersRequest{DecisionRef: "DEC-2026-001", Acknowledged: true},
		})
		requireErr(t, err, usecase.KindAuthorization, "PERMISSION_REQUIRED")
		_, err = f.s.disableSharedWorkers(ctx, &policyAppInput{ClientID: f.clientID, AppCode: f.codeA})
		requireErr(t, err, usecase.KindAuthorization, "PERMISSION_REQUIRED")
	}

	// 2. Validation: Decision Register reference and acknowledgement are mandatory.
	_, err := f.s.enableSharedWorkers(f.actx, &enableSharedWorkersInput{
		ClientID: f.clientID, AppCode: f.codeA,
		Body: EnableFieldSharedWorkersRequest{DecisionRef: "   ", Acknowledged: true},
	})
	requireErr(t, err, usecase.KindValidation, "DECISION_REF_REQUIRED")

	_, err = f.s.enableSharedWorkers(f.actx, &enableSharedWorkersInput{
		ClientID: f.clientID, AppCode: f.codeA,
		Body: EnableFieldSharedWorkersRequest{DecisionRef: "DEC-2026-001", Acknowledged: false},
	})
	requireErr(t, err, usecase.KindValidation, "ACKNOWLEDGEMENT_REQUIRED")

	// 3. Cannot create a shared worker before the app is opted in.
	pinVal := "482915"
	_, err = f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "GATE-SHARED", Name: "Gate Shared",
		AppCodes: []string{f.codeA}, Pin: &pinVal, IsShared: on(),
	}})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkersNotEnabled)

	// 4. Platform admin enables shared workers for appA only.
	enabled, err := f.s.enableSharedWorkers(f.actx, &enableSharedWorkersInput{
		ClientID: f.clientID, AppCode: f.codeA,
		Body: EnableFieldSharedWorkersRequest{
			DecisionRef:  "DEC-2026-042",
			Reason:       "Shared handheld pool at gate",
			Acknowledged: true,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, f.codeA, enabled.Body.AppCode)
	assert.Equal(t, "DEC-2026-042", enabled.Body.DecisionRef)
	assert.Equal(t, "Shared handheld pool at gate", enabled.Body.Reason)
	assert.Equal(t, 1, f.eventCount(fieldidentity.PolicySharedWorkersEnabledType, f.clientID))
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM aud_logs WHERE operation = 'EnableSharedWorkersCommand' AND entity_id = $1 AND operation_json::text LIKE '%DEC-2026-042%'`, f.clientID))

	// List shows appA only (readable by client admin too).
	listed, err := f.s.listSharedWorkerApps(clientAdmin, &policyInput{ClientID: f.clientID})
	require.NoError(t, err)
	require.Len(t, listed.Body.Applications, 1)
	assert.Equal(t, f.codeA, listed.Body.Applications[0].AppCode)
	assert.Equal(t, "DEC-2026-042", listed.Body.Applications[0].DecisionRef)

	// 5. Creating a shared worker with invalid combinations is refused.
	// - No appCodes
	_, err = f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "SH-NOAPP", Name: "No App", Pin: &pinVal, IsShared: on(),
	}})
	requireErr(t, err, usecase.KindValidation, "APP_CODES_REQUIRED")

	// - Including non-enabled appB
	_, err = f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "SH-APPB", Name: "Wrong App",
		AppCodes: []string{f.codeA, f.codeB}, Pin: &pinVal, IsShared: on(),
	}})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkersNotEnabled)

	// - canImpersonate or isTest forbidden
	_, err = f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "SH-IMP", Name: "Imp",
		AppCodes: []string{f.codeA}, Pin: &pinVal, IsShared: on(), CanImpersonate: on(),
	}})
	requireErr(t, err, usecase.KindValidation, fieldidentity.CodeSharedWorkerForbidden)

	_, err = f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "SH-TEST", Name: "Test",
		AppCodes: []string{f.codeA}, Pin: &pinVal, IsShared: on(), IsTest: on(),
	}})
	requireErr(t, err, usecase.KindValidation, fieldidentity.CodeSharedWorkerForbidden)

	// 6. Create a valid shared worker on appA and a regular worker on appA.
	sharedOut, err := f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "GATE-SHARED", Name: "Gate Shared",
		AppCodes: []string{f.codeA}, Pin: &pinVal, IsShared: on(),
	}})
	require.NoError(t, err)
	assert.True(t, sharedOut.Body.IsShared)
	assert.True(t, sharedOut.Body.HasPin)
	assert.False(t, sharedOut.Body.PinChangeRequired, "shared worker PIN must not force rotation")

	regOut := f.ensure(f.actx, "REG-1", "Regular Worker", f.codeA)
	assert.False(t, regOut.Body.IsShared)

	// Immutability: cannot convert regular -> shared or shared -> regular via ensure.
	_, err = f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "REG-1", Name: "Regular Worker", AppCodes: []string{f.codeA}, IsShared: on(),
	}})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkerForbidden)

	// Re-ensuring an existing shared worker with isShared=false leaves it shared (immutable).
	reEnsured, err := f.s.ensureWorker(f.actx, &apicommon.In[EnsureFieldWorkerRequest]{Body: EnsureFieldWorkerRequest{
		ClientID: f.clientID, WorkerCode: "GATE-SHARED", Name: "Gate Shared", AppCodes: []string{f.codeA}, IsShared: off(),
	}})
	require.NoError(t, err)
	assert.True(t, reEnsured.Body.IsShared)
	require.NotNil(t, reEnsured.Body.Created)
	assert.False(t, *reEnsured.Body.Created)

	// Update cannot set isTest or canImpersonate on a shared worker.
	_, err = f.s.updateWorker(f.actx, &updateWorkerInput{
		ID: sharedOut.Body.ID, Body: UpdateFieldWorkerRequest{Name: "Gate Shared", CanImpersonate: on()},
	})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkerForbidden)
	_, err = f.s.updateWorker(f.actx, &updateWorkerInput{
		ID: sharedOut.Body.ID, Body: UpdateFieldWorkerRequest{Name: "Gate Shared", IsTest: on()},
	})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkerForbidden)

	// GrantApp refuses appB (not enabled for shared workers).
	_, err = f.s.grantApp(f.actx, &grantAppInput{ID: sharedOut.Body.ID, Body: GrantFieldWorkerAppRequest{AppCode: f.codeB}})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkersNotEnabled)

	// LinkWorker refuses shared worker.
	pid, _ := principalRow(t, "USER", "CLIENT", f.clientID, true)
	_, err = f.s.linkWorker(f.actx, &linkWorkerInput{ID: sharedOut.Body.ID, Body: LinkFieldWorkerRequest{PrincipalID: pid}})
	requireStatus(t, err, http.StatusUnprocessableEntity, fieldidentity.CodeInvalidLink)

	// CreateSignInCode refuses shared worker.
	_, err = f.s.createSignInCode(f.actx, &createSignInCodeInput{ID: sharedOut.Body.ID, Body: CreateFieldSignInCodeRequest{AppCode: f.codeA}})
	requireErr(t, err, usecase.KindConflict, fieldidentity.CodeSharedWorkerForbidden)

	// ResetWorkerPin keeps pinChangeRequired=false for shared worker.
	resetOut, err := f.s.resetPin(f.actx, &resetPinInput{ID: sharedOut.Body.ID, Body: ResetFieldWorkerPinRequest{}})
	require.NoError(t, err)
	assert.NotNil(t, resetOut.Body.TemporaryPin)
	assert.False(t, resetOut.Body.PinChangeRequired)

	// List filtering by isShared.
	onlyShared, err := f.s.listWorkers(f.actx, &listWorkersInput{ClientID: f.clientID, IsShared: "true"})
	require.NoError(t, err)
	require.Len(t, onlyShared.Body.Workers, 1)
	assert.Equal(t, sharedOut.Body.ID, onlyShared.Body.Workers[0].ID)

	onlyRegular, err := f.s.listWorkers(f.actx, &listWorkersInput{ClientID: f.clientID, IsShared: "false"})
	require.NoError(t, err)
	require.Len(t, onlyRegular.Body.Workers, 1)
	assert.Equal(t, regOut.Body.ID, onlyRegular.Body.Workers[0].ID)

	// 7. Disabling shared workers revokes ONLY shared sessions for appA and leaves regular worker sessions alive.
	dev := f.device(fieldidentity.ModeShared, nil, f.appA)
	sharedSess := f.session(sharedOut.Body.ID, dev.ID, f.appA)
	regSess := f.session(regOut.Body.ID, dev.ID, f.appA)

	dis, err := f.s.disableSharedWorkers(f.actx, &policyAppInput{ClientID: f.clientID, AppCode: f.codeA})
	require.NoError(t, err)
	assert.Equal(t, int64(1), dis.Body.RevokedSessions)
	assert.Equal(t, 1, f.eventCount(fieldidentity.PolicySharedWorkersDisabledType, f.clientID))

	revShared, reasonShared := f.sessionState(sharedSess.ID)
	assert.True(t, revShared)
	assert.Equal(t, fieldidentity.ReasonSharedDisabled, reasonShared)

	revReg, _ := f.sessionState(regSess.ID)
	assert.False(t, revReg, "regular worker session must remain active")

	// 8. Re-enable and verify disabling the application for the client cleans up the row.
	_, err = f.s.enableSharedWorkers(f.actx, &enableSharedWorkersInput{
		ClientID: f.clientID, AppCode: f.codeA,
		Body: EnableFieldSharedWorkersRequest{DecisionRef: "DEC-2026-043", Acknowledged: true},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM field_shared_worker_apps WHERE client_id = $1 AND application_id = $2`, f.clientID, f.appA))

	cfgRepo := application.NewClientConfigRepo(pool)
	cfg, err := cfgRepo.FindByApplicationAndClient(context.Background(), f.appA, f.clientID)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	cfg.Disable()
	tx, err := pool.Begin(context.Background())
	require.NoError(t, err)
	require.NoError(t, cfgRepo.Persist(context.Background(), cfg, usecaseTx(tx)))
	require.NoError(t, tx.Commit(context.Background()))
	assert.Equal(t, 0, f.count(`SELECT COUNT(*) FROM field_shared_worker_apps WHERE client_id = $1 AND application_id = $2`, f.clientID, f.appA))
}
