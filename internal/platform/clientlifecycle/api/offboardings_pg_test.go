//go:build integration

package api

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	clientops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/client/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

const (
	permClaim  = "platform:application-service:client-offboarding:claim"
	permReport = "platform:application-service:client-offboarding:report"
)

// offSetup is item 1's fixture with the offboarding routes' dependencies.
func offSetup(t *testing.T) fixture {
	t.Helper()
	f := setup(t)
	pool := testpg.Pool(t)
	f.s.Clients = client.NewRepository(pool)
	f.s.Offboardings = clientlifecycle.NewOffboardingRepository(pool)
	f.s.UoW = testpg.NewUoW(t)
	f.s.Now = testpg.NanoClock
	return f
}

// operatorCtx is a human operator at anchor tier with every application and
// super-admin's wildcard.
func operatorCtx() context.Context {
	return auth.WithContext(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_operator0001", Scope: auth.ScopeAnchor, AllApplications: true,
		Permissions: []string{"platform:*:*:*"}, PrincipalType: auth.PrincipalTypeUser,
	})
}

func announceBody(days int, apps ...string) AnnounceOffboardingRequest {
	return AnnounceOffboardingRequest{OffboardDate: time.Now().Add(time.Duration(days) * 24 * time.Hour), ApplicationIDs: apps}
}

// announcements counts the addressed announcements of a client to an application.
func announcements(t *testing.T, appCode, clientID string) int {
	t.Helper()
	var n int
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM msg_events WHERE type = 'platform:lifecycle:client:changed'
		   AND audience_application_code = $1 AND subject = $2`, appCode, "platform.client."+clientID).Scan(&n))
	return n
}

func count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// The whole path (sections 5 to 7): announce, the refusals while it is open,
// the claim, the report and the removal in its transaction.
func TestOffboarding_AnnounceClaimReportRemovesTheEntitlement(t *testing.T) {
	f := offSetup(t)
	pool := testpg.Pool(t)
	ctx := context.Background()
	op := operatorCtx()
	svc := svcCtx(f.ownID, permClientStateView, permClaim, permReport)
	otherSvc := svcCtx(f.otherID, permClientStateView, permClaim, permReport)

	// The application's per-client values go; another application's and its
	// application-wide ones stay.
	for _, row := range [][3]any{{f.own, &f.active, "CLIENT"}, {f.other, &f.active, "CLIENT"}, {f.own, nil, "GLOBAL"}} {
		_, err := pool.Exec(ctx, `INSERT INTO app_platform_configs (id, application_code, section, property, scope, client_id, value_type, value)
			VALUES ($1, $2, 'sec', 'prop', $3, $4, 'SECRET', 'v')`, tsid.Generate(tsid.PlatformConfig), row[0], row[2], row[1])
		require.NoError(t, err)
	}

	out, err := f.s.announce(op, &announceInput{ID: f.active, Body: announceBody(40, f.ownID)})
	require.NoError(t, err)
	require.Len(t, out.Body.Items, 1)
	o := out.Body.Items[0]
	assert.Regexp(t, `^cof_`, o.ID)
	assert.Equal(t, "OPEN", o.Status)
	assert.Equal(t, f.ownID, o.ApplicationID)
	assert.Equal(t, 1, announcements(t, f.own, f.active), "the announcement is announced to the application")

	st, err := f.s.get(svc, &getInput{AppCode: f.own, ClientID: f.active})
	require.NoError(t, err)
	require.NotNil(t, st.Body.Offboarding, "the answer carries the open offboarding")
	assert.Equal(t, o.ID, st.Body.Offboarding.ID)
	assert.Nil(t, st.Body.Offboarding.ClaimedAt)
	rev := st.Body.Revision
	assert.Positive(t, rev)

	t.Run("refusals while it is open", func(t *testing.T) {
		_, err := f.s.announce(op, &announceInput{ID: f.active, Body: announceBody(40, f.ownID)})
		testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_OPEN")

		configs := application.NewClientConfigRepo(pool)
		_, err = usecaseop.Run(op, f.s.UoW, appops.DisableApplicationForClient(configs),
			appops.DisableForClientCommand{ApplicationID: f.ownID, ClientID: f.active}, testpg.TestEC())
		testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_OPEN")

		_, err = usecaseop.Run(op, f.s.UoW, appops.UpdateClientApplications(f.s.Apps, f.s.Clients, configs),
			appops.UpdateClientApplicationsCommand{ClientID: f.active, EnabledApplicationIDs: []string{}}, testpg.TestEC())
		testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_OPEN")

		_, err = usecaseop.Run(op, f.s.UoW, clientops.DeleteClient(f.s.Clients), clientops.DeleteCommand{ID: f.active}, testpg.TestEC())
		testpg.RequireUsecaseError(t, err, usecase.KindConflict, "CLIENT_OFFBOARDING_OPEN")

		_, err = usecaseop.Run(op, f.s.UoW, clientops.SuspendClient(f.s.Clients),
			clientops.SuspendCommand{ID: f.active, Reason: "a hold"}, testpg.TestEC())
		require.NoError(t, err, "a suspension is a hold, still allowed")
		assert.Equal(t, 1, count(t, `SELECT count(*) FROM app_client_configs WHERE application_id = $1 AND client_id = $2 AND enabled`, f.ownID, f.active))
	})

	_, err = f.s.report(svc, &reportInput{AppCode: f.own, OffboardingID: o.ID, Body: reportBody()})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_NOT_CLAIMED")

	c, err := f.s.claim(otherSvc, &offboardingInput{AppCode: f.other, OffboardingID: o.ID})
	require.NoError(t, err)
	assert.Equal(t, "UNKNOWN", c.Body.Result, "another application's offboarding is unknown, never 403 (D10)")

	c, err = f.s.claim(svc, &offboardingInput{AppCode: f.own, OffboardingID: o.ID})
	require.NoError(t, err)
	assert.Equal(t, "ACCEPTED", c.Body.Result)
	require.NotNil(t, c.Body.ClaimedAt)
	again, err := f.s.claim(svc, &offboardingInput{AppCode: f.own, OffboardingID: o.ID})
	require.NoError(t, err)
	assert.Equal(t, "ACCEPTED", again.Body.Result)
	assert.True(t, c.Body.ClaimedAt.Equal(*again.Body.ClaimedAt), "a second claim answers the first claimedAt")

	_, err = f.s.cancel(op, &cancelInput{ID: f.active, OffboardingID: o.ID})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_CLAIMED")

	st, err = f.s.get(svc, &getInput{AppCode: f.own, ClientID: f.active})
	require.NoError(t, err)
	require.NotNil(t, st.Body.Offboarding.ClaimedAt)
	assert.Greater(t, st.Body.Revision, rev, "the claim raises the revision")

	_, err = f.s.report(otherSvc, &reportInput{AppCode: f.other, OffboardingID: o.ID, Body: reportBody()})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "OFFBOARDING_NOT_FOUND")

	r, err := f.s.report(svc, &reportInput{AppCode: f.own, OffboardingID: o.ID, Body: reportBody()})
	require.NoError(t, err)
	assert.False(t, r.Body.ReportedAt.IsZero())
	r2, err := f.s.report(svc, &reportInput{AppCode: f.own, OffboardingID: o.ID, Body: reportBody()})
	require.NoError(t, err)
	assert.True(t, r.Body.ReportedAt.Equal(r2.Body.ReportedAt), "a repeat answers the first reportedAt")

	// Section 7: the entitlement and the application's per-client values are
	// gone; the read answers 404; the others stay.
	assert.Zero(t, count(t, `SELECT count(*) FROM app_client_configs WHERE application_id = $1 AND client_id = $2`, f.ownID, f.active))
	assert.Zero(t, count(t, `SELECT count(*) FROM app_platform_configs WHERE application_code = $1 AND client_id = $2`, f.own, f.active))
	assert.Equal(t, 1, count(t, `SELECT count(*) FROM app_platform_configs WHERE application_code = $1 AND client_id = $2`, f.other, f.active))
	assert.Equal(t, 1, count(t, `SELECT count(*) FROM app_platform_configs WHERE application_code = $1 AND client_id IS NULL`, f.own))
	_, err = f.s.get(svc, &getInput{AppCode: f.own, ClientID: f.active})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "CLIENT_STATE_NOT_FOUND")
	// announce, claim, suspension, report; the repeats announce nothing.
	assert.Equal(t, 4, announcements(t, f.own, f.active))
	assert.Zero(t, announcements(t, f.other, f.active), "nothing reaches the other application")

	l, err := f.s.listOffboardings(op, &apicommon.IDInput{ID: f.active})
	require.NoError(t, err)
	require.Len(t, l.Body.Items, 1)
	got := l.Body.Items[0]
	assert.Equal(t, "REPORTED", got.Status)
	assert.Equal(t, f.own, got.ApplicationCode)
	require.NotNil(t, got.EntitlementRemovedAt)
	require.NotNil(t, got.PurgedAt)
	assert.Nil(t, got.KeyDestroyedAt)

	// The client may be deleted once none is open or claimed.
	_, err = usecaseop.Run(op, f.s.UoW, clientops.DeleteClient(f.s.Clients), clientops.DeleteCommand{ID: f.active}, testpg.TestEC())
	require.NoError(t, err)
}

func reportBody() ReportOffboardingRequest {
	now := time.Now().UTC()
	return ReportOffboardingRequest{PurgeStartedAt: now.Add(-time.Hour), PurgedAt: now.Add(-time.Minute), NoCopyAfter: now.Add(30 * 24 * time.Hour)}
}

// A cancel before a claim: the claim then answers CANCELLED, the report and a
// second cancel are refused, and the application may be disabled again.
func TestOffboarding_CancelBeforeAClaim(t *testing.T) {
	f := offSetup(t)
	op := operatorCtx()
	svc := svcCtx(f.ownID, permClaim, permReport)

	out, err := f.s.announce(op, &announceInput{ID: f.suspended, Body: announceBody(31, f.ownID)})
	require.NoError(t, err, "a suspended client may be offboarded")
	id := out.Body.Items[0].ID

	_, err = f.s.cancel(op, &cancelInput{ID: f.otherOnly, OffboardingID: id})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "OFFBOARDING_NOT_FOUND")

	cancelled, err := f.s.cancel(op, &cancelInput{ID: f.suspended, OffboardingID: id})
	require.NoError(t, err)
	assert.Equal(t, "CANCELLED", cancelled.Body.Status)
	assert.NotNil(t, cancelled.Body.CancelledAt)

	c, err := f.s.claim(svc, &offboardingInput{AppCode: f.own, OffboardingID: id})
	require.NoError(t, err)
	assert.Equal(t, "CANCELLED", c.Body.Result)
	assert.Nil(t, c.Body.ClaimedAt)

	_, err = f.s.cancel(op, &cancelInput{ID: f.suspended, OffboardingID: id})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_CLOSED")
	_, err = f.s.report(svc, &reportInput{AppCode: f.own, OffboardingID: id, Body: reportBody()})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, "OFFBOARDING_CLOSED")

	c, err = f.s.claim(svc, &offboardingInput{AppCode: f.own, OffboardingID: "cof_0000000000000"})
	require.NoError(t, err)
	assert.Equal(t, "UNKNOWN", c.Body.Result)

	_, err = usecaseop.Run(op, f.s.UoW, appops.DisableApplicationForClient(application.NewClientConfigRepo(testpg.Pool(t))),
		appops.DisableForClientCommand{ApplicationID: f.ownID, ClientID: f.suspended}, testpg.TestEC())
	require.NoError(t, err, "once cancelled the application may be disabled")

	// A new offboarding of the pair may be announced once the last is closed.
	_, err = usecaseop.Run(op, f.s.UoW, appops.EnableApplicationForClient(f.s.Apps, f.s.Clients, application.NewClientConfigRepo(testpg.Pool(t))),
		appops.EnableForClientCommand{ApplicationID: f.ownID, ClientID: f.suspended}, testpg.TestEC())
	require.NoError(t, err)
	_, err = f.s.announce(op, &announceInput{ID: f.suspended, Body: announceBody(31, f.ownID)})
	require.NoError(t, err)
}

func TestOffboarding_AnnounceRefusals(t *testing.T) {
	f := offSetup(t)
	op := operatorCtx()

	cases := []struct {
		name string
		in   announceInput
		kind usecase.Kind
		code string
	}{
		{"date nearer than the minimum notice", announceInput{ID: f.active, Body: announceBody(29, f.ownID)}, usecase.KindValidation, "OFFBOARD_DATE_TOO_NEAR"},
		{"no date", announceInput{ID: f.active, Body: AnnounceOffboardingRequest{ApplicationIDs: []string{f.ownID}}}, usecase.KindValidation, "OFFBOARD_DATE_REQUIRED"},
		{"neither applications nor all", announceInput{ID: f.active, Body: announceBody(40)}, usecase.KindValidation, "APPLICATIONS_REQUIRED"},
		{"both applications and all", announceInput{ID: f.active, Body: AnnounceOffboardingRequest{
			OffboardDate: time.Now().Add(40 * 24 * time.Hour), ApplicationIDs: []string{f.ownID}, AllApplications: true,
		}}, usecase.KindValidation, "APPLICATIONS_REQUIRED"},
		{"an application not enabled", announceInput{ID: f.disabled, Body: announceBody(40, f.ownID)}, usecase.KindConflict, "APPLICATION_NOT_ENABLED"},
		{"an application never entitled", announceInput{ID: f.active, Body: announceBody(40, f.otherID)}, usecase.KindConflict, "APPLICATION_NOT_ENABLED"},
		{"all, with none enabled", announceInput{ID: f.disabled, Body: AnnounceOffboardingRequest{
			OffboardDate: time.Now().Add(40 * 24 * time.Hour), AllApplications: true,
		}}, usecase.KindValidation, "NO_APPLICATIONS"},
		{"an unknown client", announceInput{ID: "clt_0000000000000", Body: announceBody(40, f.ownID)}, usecase.KindNotFound, "Client_NOT_FOUND"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in
			_, err := f.s.announce(op, &in)
			testpg.RequireUsecaseError(t, err, c.kind, c.code)
		})
	}
	assert.Zero(t, count(t, `SELECT count(*) FROM tnt_client_offboardings WHERE client_id = ANY($1)`,
		[]string{f.active, f.disabled}), "a refused announcement writes nothing")

	t.Run("all: one per application enabled now", func(t *testing.T) {
		out, err := f.s.announce(op, &announceInput{ID: f.otherOnly, Body: AnnounceOffboardingRequest{
			OffboardDate: time.Now().Add(40 * 24 * time.Hour), AllApplications: true,
		}})
		require.NoError(t, err)
		require.Len(t, out.Body.Items, 1)
		assert.Equal(t, f.otherID, out.Body.Items[0].ApplicationID)
	})

	t.Run("the minimum notice is the deployment's", func(t *testing.T) {
		s := *f.s
		s.MinNotice = 5 * 24 * time.Hour
		_, err := s.announce(op, &announceInput{ID: f.active, Body: announceBody(6, f.ownID)})
		require.NoError(t, err)
	})
}

// Operator only, never a service account (section 5.2): a service account is
// refused every operator act, whatever its roles grant.
func TestOffboarding_OperatorActsRefusedToAServiceAccount(t *testing.T) {
	f := offSetup(t)
	out, err := f.s.announce(operatorCtx(), &announceInput{ID: f.active, Body: announceBody(40, f.ownID)})
	require.NoError(t, err)
	id := out.Body.Items[0].ID

	callers := map[string]struct {
		ac   *auth.AuthContext
		code string
	}{
		"a service account with every permission and every application": {&auth.AuthContext{
			PrincipalID: "prn_svcall00001", Scope: auth.ScopeAnchor, AllApplications: true,
			Permissions: []string{"platform:*:*:*"}, PrincipalType: auth.PrincipalTypeService,
		}, "PRINCIPAL_NOT_HUMAN"},
		"an application's own service account holding the permission": {&auth.AuthContext{
			PrincipalID: "prn_svcown00001", Scope: auth.ScopeAnchor, Applications: []string{f.ownID},
			Permissions: []string{"platform:admin:client:offboard"}, PrincipalType: auth.PrincipalTypeService,
		}, "APPLICATION_ACCESS_REQUIRED"},
		"a human platform admin (the role does not hold it, D6)": {&auth.AuthContext{
			PrincipalID: "prn_admin000001", Scope: auth.ScopeAnchor, AllApplications: true,
			Permissions:   []string{"platform:admin:client:view", "platform:admin:client:suspend", "platform:admin:client:delete"},
			PrincipalType: auth.PrincipalTypeUser,
		}, "PERMISSION_REQUIRED"},
		"a human below anchor tier": {&auth.AuthContext{
			PrincipalID: "prn_cli00000001", Scope: auth.ScopeClient, Clients: []string{f.active}, AllApplications: true,
			Permissions: []string{"platform:admin:client:offboard"}, PrincipalType: auth.PrincipalTypeUser,
		}, "ANCHOR_REQUIRED"},
	}
	for name, c := range callers {
		t.Run(name, func(t *testing.T) {
			ctx := auth.WithContext(context.Background(), c.ac)
			_, err := f.s.announce(ctx, &announceInput{ID: f.suspended, Body: announceBody(40, f.ownID)})
			testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, c.code)
			_, err = f.s.listOffboardings(ctx, &apicommon.IDInput{ID: f.active})
			testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, c.code)
			_, err = f.s.cancel(ctx, &cancelInput{ID: f.active, OffboardingID: id})
			testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, c.code)
		})
	}
	assert.Equal(t, 1, count(t, `SELECT count(*) FROM tnt_client_offboardings WHERE client_id = ANY($1)`,
		[]string{f.active, f.suspended}), "nothing was announced or cancelled")
	assert.Equal(t, 1, count(t, `SELECT count(*) FROM tnt_client_offboardings WHERE id = $1 AND status = 'OPEN'`, id))

	t.Run("the claim and the report need their permission and the application", func(t *testing.T) {
		_, err := f.s.claim(svcCtx(f.ownID, permReport), &offboardingInput{AppCode: f.own, OffboardingID: id})
		testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "PERMISSION_REQUIRED")
		_, err = f.s.report(svcCtx(f.ownID, permClaim), &reportInput{AppCode: f.own, OffboardingID: id, Body: reportBody()})
		testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "PERMISSION_REQUIRED")
		_, err = f.s.claim(svcCtx(f.otherID, permClaim), &offboardingInput{AppCode: f.own, OffboardingID: id})
		testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "FORBIDDEN")
	})
}
