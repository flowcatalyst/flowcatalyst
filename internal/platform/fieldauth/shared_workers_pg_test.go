//go:build integration

package fieldauth

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	sdkauth "github.com/flowcatalyst/go-sdk/auth"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func (e *env) enableShared(t *testing.T, appID, decisionRef string) {
	t.Helper()
	_, err := usecaseop.RunTx(e.actx, e.s.UoW, e.s.Ops.EnableSharedWorkers(), fieldidentity.EnableSharedWorkersCommand{
		ClientID: e.clientID, ApplicationID: appID, DecisionRef: decisionRef, Reason: "test exception", Acknowledged: true,
	}, auth.NewExecutionContext(e.actx))
	require.NoError(t, err)
}

func (e *env) disableShared(t *testing.T, appID string) int64 {
	t.Helper()
	n, err := usecaseop.RunTx(e.actx, e.s.UoW, e.s.Ops.DisableSharedWorkers(), fieldidentity.DisableSharedWorkersCommand{
		ClientID: e.clientID, ApplicationID: appID,
	}, auth.NewExecutionContext(e.actx))
	require.NoError(t, err)
	return n
}

func (e *env) sharedWorker(t *testing.T, code, pinValue string, apps ...string) string {
	t.Helper()
	ev, err := e.s.Ops.RunEnsureWorker(e.actx, e.s.UoW, fieldidentity.EnsureWorkerCommand{
		ClientID: e.clientID, WorkerCode: code, Name: "Shared " + code, AppCodes: apps, PIN: pinValue, IsShared: true,
	}, auth.NewExecutionContext(e.actx))
	require.NoError(t, err)
	return ev.ID
}

func on() *bool { v := true; return &v }

func TestSharedWorkerDeviceAuthGuardrailsAnd24hCap(t *testing.T) {
	e := newEnv(t, envOpts{limits: roomyLimits()})
	e.photos()
	admin := e.adminAPI()
	e.enableShared(t, e.appA, "DEC-2026-100")

	// Client policy allows unenrolled devices, badge-only, unlock keys, and worker self-photo —
	// shared workers MUST override/refuse all of these.
	e.putPolicy(t, fieldidentity.PutPolicyCommand{
		RequireEnrolledDevice: false,
		BadgeOnlyLogin:        true,
		UnlockKeysEnabled:     true,
		PhotosEnabled:         on(),
		WorkerMaySetOwnPhoto:  true,
		SharedIdleSecs:        new(3600),
		ShiftMaxSecs:          new(43200),
	})

	sharedID := e.sharedWorker(t, "YARD-POOL", goodPIN, e.codeA)
	regID := e.worker("REG-USER", goodPIN, false, e.codeA)

	// 1. Enrolled SHARED device login succeeds: pinChangeRequired=false, shared=true in JWT + SDK + introspect,
	// unlockKeys.allowed=false, canSetOwnPhoto=false, and 24-hour absolute session cap (vs 12h for regular worker).
	devShared := e.enrolled(fieldidentity.ModeShared, e.codeA)
	before := time.Now().UTC()
	in := mustLogin(t, devShared, e.codeA, "YARD-POOL", goodPIN)
	assert.Equal(t, false, in.body["pinChangeRequired"])
	assert.False(t, unlockKeysOf(t, in.body).allowed)
	workerObj, _ := in.body["worker"].(map[string]any)
	assert.Equal(t, false, workerObj["canSetOwnPhoto"])

	claims := tokenPayload(t, in.access)
	assert.Equal(t, true, claims["shared"])
	assert.Equal(t, devShared.id, claims["device_id"])

	// Introspection exposes shared=true.
	intr := adminPost(t, admin, "/api/field-tokens/introspect", map[string]any{"token": in.access})
	assert.Equal(t, true, intr["active"])
	assert.Equal(t, true, intr["shared"])

	// Go SDK FieldTokenVerifier exposes Shared=true.
	jwks := e.jwksServer()
	v := sdkauth.NewFieldTokenVerifier(sdkauth.FieldTokenVerifierConfig{Issuer: issuer, AppCode: e.codeA, JWKSURL: jwks.URL})
	appURL := "https://app.example.test/api/gate"
	proof := devShared.proof(http.MethodPost, "/x", in.access, proofOpts{htu: appURL})
	p, err := v.Verify(context.Background(), "DPoP "+in.access, proof, http.MethodPost, appURL)
	require.NoError(t, err)
	assert.True(t, p.Shared)
	assert.Equal(t, sharedID, p.WorkerID)

	// Absolute session cap on SHARED enrolled device: 24h for shared worker, 12h for regular worker.
	var sharedAbs, regAbs time.Time
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT absolute_expires_at FROM field_sessions WHERE identity_id = $1 ORDER BY issued_at DESC LIMIT 1`, sharedID).Scan(&sharedAbs))
	assert.InDelta(t, 24*time.Hour.Seconds(), sharedAbs.Sub(before).Seconds(), 30, "shared worker must get 24h absolute cap")

	regBefore := time.Now().UTC()
	_ = mustLogin(t, devShared, e.codeA, "REG-USER", goodPIN)
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT absolute_expires_at FROM field_sessions WHERE identity_id = $1 ORDER BY issued_at DESC LIMIT 1`, regID).Scan(&regAbs))
	assert.InDelta(t, 12*time.Hour.Seconds(), regAbs.Sub(regBefore).Seconds(), 30, "regular worker on SHARED device keeps 12h cap")

	// 2. Second enrolled device can sign in concurrently with the same shared worker.
	devShared2 := e.enrolled(fieldidentity.ModeShared, e.codeA)
	in2 := mustLogin(t, devShared2, e.codeA, "YARD-POOL", goodPIN)
	assert.NotEqual(t, in.refresh, in2.refresh)
	assert.True(t, e.introspectActive(admin, in.access))
	assert.True(t, e.introspectActive(admin, in2.access))

	// 3. Unenrolled device is refused with anti-oracle 401 INVALID_CREDENTIALS, attempt recorded
	// SHARED_REQUIRES_ENROLLED_DEVICE, and worker failure counter is NOT incremented.
	unenrolled := e.newDevice()
	rUn := unenrolled.loginUn(e.codeA, "YARD-POOL", goodPIN)
	assert.Equal(t, http.StatusUnauthorized, rUn.Code, rUn.Body.String())
	assert.Equal(t, "INVALID_CREDENTIALS", rUn.str("error"))
	assert.Equal(t, 1, e.q(`SELECT COUNT(*) FROM field_login_attempts WHERE identity_id = $1 AND failure_reason = 'SHARED_REQUIRES_ENROLLED_DEVICE'`, sharedID))
	assert.Zero(t, e.failures(sharedID), "unenrolled refusal must not increment failure counter")

	// 4. Badge-only login is refused for shared workers even when client policy has badgeOnlyLogin=true.
	badgeToken, err := fieldidentity.NewBadgeToken()
	require.NoError(t, err)
	_, err = usecaseop.RunTx(e.actx, e.s.UoW, e.s.Ops.IssueBadge(), fieldidentity.IssueBadgeCommand{
		ID: sharedID, Label: "shared badge", Token: badgeToken,
	}, auth.NewExecutionContext(e.actx))
	require.NoError(t, err)
	rBadge := devShared.loginBadge(e.codeA, badgeToken, "")
	assert.Equal(t, http.StatusBadRequest, rBadge.Code, rBadge.Body.String())
	assert.Equal(t, "PIN_REQUIRED", rBadge.str("error"))

	// 5. Device PIN change is refused with 403 SHARED_WORKER_PIN_IMMUTABLE.
	rPin := devShared.callBearer("/field/auth/pin", map[string]any{
		"currentPin": goodPIN, "newPin": "739162",
	}, in.access)
	assert.Equal(t, http.StatusForbidden, rPin.Code, rPin.Body.String())
	assert.Equal(t, fieldidentity.CodeSharedWorkerPinImmutable, rPin.str("error"))

	// 6. Unlock key registration is refused even on a PERSONAL enrolled device.
	devPersonal := e.enrolled(fieldidentity.ModePersonal, e.codeA)
	inPersonal := mustLogin(t, devPersonal, e.codeA, "YARD-POOL", goodPIN)
	assert.False(t, unlockKeysOf(t, inPersonal.body).allowed)
	uk := newUnlockKey(t)
	rUK := uk.register(devPersonal, inPersonal, nil, nil)
	assert.Equal(t, http.StatusForbidden, rUK.Code, rUK.Body.String())
	assert.Equal(t, fieldidentity.CodeUnlockKeysDisabled, rUK.str("error"))

	// 7. Own photo set is refused for shared worker even when workerMaySetOwnPhoto=true.
	rPhoto := devShared.setPhoto(in.access, solidJPEG(t, 64, 64, cRed))
	assert.Equal(t, http.StatusForbidden, rPhoto.Code, rPhoto.Body.String())

	// 8. Supervisor act-as targeting a shared worker is refused.
	supEv, err := e.s.Ops.RunEnsureWorker(e.actx, e.s.UoW, fieldidentity.EnsureWorkerCommand{
		ClientID: e.clientID, WorkerCode: "SUP-1", Name: "Supervisor", AppCodes: []string{e.codeA}, PIN: goodPIN, CanImpersonate: true,
	}, auth.NewExecutionContext(e.actx))
	require.NoError(t, err)
	_, err = testpg.Pool(t).Exec(context.Background(), `UPDATE field_identities SET pin_change_required = FALSE WHERE id = $1`, supEv.ID)
	require.NoError(t, err)
	supIn := mustLogin(t, devShared, e.codeA, "SUP-1", goodPIN)
	rAct := devShared.callBearer("/field/auth/act-as", map[string]any{
		"workerCode": "YARD-POOL", "pin": goodPIN,
	}, supIn.access)
	assert.Equal(t, http.StatusForbidden, rAct.Code, rAct.Body.String())
	assert.Equal(t, "NO_APP_ACCESS", rAct.str("error"))

	// 9. Disabling shared workers for appA revokes active sessions and blocks both refresh and login.
	revoked := e.disableShared(t, e.appA)
	assert.GreaterOrEqual(t, revoked, int64(3))
	assert.Equal(t, http.StatusUnauthorized, devShared.refresh(in.refresh).Code)
	assert.Equal(t, http.StatusUnauthorized, devShared2.refresh(in2.refresh).Code)
	assert.False(t, e.introspectActive(admin, in.access))

	rAfter := devShared.call("/field/auth/login", map[string]any{
		"client": e.ident, "workerCode": "YARD-POOL", "pin": goodPIN, "appCode": e.codeA,
	})
	assert.Equal(t, http.StatusForbidden, rAfter.Code, rAfter.Body.String())
	assert.Equal(t, "NO_APP_ACCESS", rAfter.str("error"))
}
