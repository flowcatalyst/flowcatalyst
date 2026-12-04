//go:build integration

package sdksync

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	mailtypeops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func newMailTypesSyncState(t *testing.T) (*State, map[string]string) {
	t.Helper()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	apps := application.NewRepository(pool)
	ids := map[string]string{}
	for _, code := range []string{"platform", "mailalpha", "mailbeta"} {
		a, err := apps.FindByCode(t.Context(), code)
		require.NoError(t, err)
		if a == nil {
			_, err = usecaseop.Run(t.Context(), uow, appops.CreateApplication(apps), appops.CreateCommand{Code: code, Name: code}, testpg.TestEC())
			require.NoError(t, err)
			a, err = apps.FindByCode(t.Context(), code)
			require.NoError(t, err)
		}
		ids[code] = string(a.ID)
	}
	for _, code := range []string{"mailalpha", "mailbeta"} {
		_, err := pool.Exec(t.Context(), `DELETE FROM usage_meters WHERE code LIKE 'platform:mail:' || $1 || ':%'`, code)
		require.NoError(t, err)
		_, err = pool.Exec(t.Context(), `DELETE FROM mail_types WHERE application_id = $1`, ids[code])
		require.NoError(t, err)
	}
	return &State{Apps: apps, MailTypes: mailtype.NewRepository(pool), Meters: meter.NewRepository(pool), UoW: uow}, ids
}

func mailTypeSA(ids ...string) *auth.AuthContext {
	return &auth.AuthContext{
		PrincipalID: "prn_svc", Scope: auth.ScopeAnchor, Applications: ids,
		Permissions: []string{"platform:application-service:mail-types:sync"}, PrincipalType: auth.PrincipalTypeService,
	}
}

func mailTypesReq(app string, types ...syncMailTypeRequest) *syncMailTypesInput {
	return &syncMailTypesInput{AppCode: app, Body: syncMailTypesRequest{MailTypes: types}}
}

// A new type is created with its platform meter; a listed one is updated; an unlisted one is kept;
// the operator's window and essential mark survive a sync.
func TestSyncMailTypes_CreatesWithMetersAndKeepsTheOperatorsSettings(t *testing.T) {
	s, ids := newMailTypesSyncState(t)
	ctx := ctxOf(mailTypeSA(ids["mailalpha"]))
	desc := "Sent when an invoice is issued"
	invoice := syncMailTypeRequest{Code: "mailalpha:billing:invoice:issued", Name: "Invoice issued", Description: &desc, RepeatWindowSeconds: 3600}
	signIn := syncMailTypeRequest{Code: "mailalpha:auth:sign-in:code", Name: "Sign-in code", RepeatWindowSeconds: 0}

	out, err := s.syncMailTypes(ctx, mailTypesReq("mailalpha", invoice, signIn))
	require.NoError(t, err)
	assert.Equal(t, SyncResultResponse{ApplicationCode: "mailalpha", Created: 2, SyncedCodes: []string{invoice.Code, signIn.Code}}, out.Body)

	ty, err := s.MailTypes.FindByCode(ctx, invoice.Code)
	require.NoError(t, err)
	require.NotNil(t, ty)
	assert.Equal(t, ids["mailalpha"], ty.ApplicationID)
	assert.Equal(t, "billing", ty.Subdomain)
	assert.Equal(t, time.Hour, ty.RepeatWindow())
	m, err := s.Meters.FindByID(ctx, ty.MeterID)
	require.NoError(t, err)
	require.NotNil(t, m, "the type's platform meter is written with it")
	assert.Equal(t, mailtype.MeterCode("mailalpha", ty.ID), m.Code)
	assert.Equal(t, ids["platform"], m.ApplicationID)
	assert.Equal(t, "delivery", m.Unit)

	// unchanged: nothing written
	out, err = s.syncMailTypes(ctx, mailTypesReq("mailalpha", invoice, signIn))
	require.NoError(t, err)
	assert.Zero(t, out.Body.Created+out.Body.Updated+out.Body.Deleted)

	// the operator turns repeat protection off and marks it essential
	zero := int64(0)
	_, err = usecaseop.Run(ctx, s.UoW, mailtypeops.UpdateMailTypeSettings(s.MailTypes),
		mailtypeops.UpdateMailTypeSettingsCommand{TypeID: ty.ID, Essential: true, RepeatWindowSeconds: &zero}, testpg.TestEC())
	require.NoError(t, err)

	// a sync that changes the declared window and leaves signIn out: updated, signIn kept, the
	// operator's settings untouched
	invoice.RepeatWindowSeconds = 600
	out, err = s.syncMailTypes(ctx, mailTypesReq("mailalpha", invoice))
	require.NoError(t, err)
	assert.Equal(t, uint32(1), out.Body.Updated)
	assert.Zero(t, out.Body.Deleted)
	ty, err = s.MailTypes.FindByCode(ctx, invoice.Code)
	require.NoError(t, err)
	assert.Equal(t, int32(600), ty.DeclaredRepeatWindowSeconds)
	assert.True(t, ty.Essential)
	assert.Equal(t, time.Duration(0), ty.RepeatWindow(), "the operator's value wins")
	kept, err := s.MailTypes.FindByCode(ctx, signIn.Code)
	require.NoError(t, err)
	assert.NotNil(t, kept, "an unlisted type is kept")
}

func TestSyncMailTypes_Refusals(t *testing.T) {
	s, ids := newMailTypesSyncState(t)
	ctx := ctxOf(mailTypeSA(ids["mailalpha"]))
	ok := syncMailTypeRequest{Code: "mailalpha:a:b:c", Name: "C", RepeatWindowSeconds: 600}
	for want, req := range map[string]*syncMailTypesInput{
		"MAIL_TYPE_CODE_INVALID": mailTypesReq("mailalpha", syncMailTypeRequest{Code: "mailalpha:a:b", Name: "C"}),
		"MAIL_TYPE_NOT_OWNED":    mailTypesReq("mailalpha", syncMailTypeRequest{Code: "mailbeta:a:b:c", Name: "C"}),
		"MAIL_TYPE_DUPLICATE":    mailTypesReq("mailalpha", ok, ok),
		"MAIL_TYPE_INVALID":      mailTypesReq("mailalpha", syncMailTypeRequest{Code: "mailalpha:a:b:c", Name: "C", RepeatWindowSeconds: 86_401}),
	} {
		_, err := s.syncMailTypes(ctx, req)
		ue := usecase.AsError(err)
		require.NotNil(t, ue, "%s: err = %v", want, err)
		assert.Equal(t, want, ue.Code)
		got, err := s.MailTypes.FindByCode(ctx, "mailalpha:a:b:c")
		require.NoError(t, err)
		assert.Nil(t, got, "%s: nothing written", want)
	}

	// another application's credential, a credential without the permission, an unknown application
	_, err := s.syncMailTypes(ctxOf(mailTypeSA(ids["mailbeta"])), mailTypesReq("mailalpha", ok))
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	noPerm := mailTypeSA(ids["mailalpha"])
	noPerm.Permissions = []string{"platform:application-service:meters:sync"}
	_, err = s.syncMailTypes(ctxOf(noPerm), mailTypesReq("mailalpha", ok))
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	_, err = s.syncMailTypes(ctx, mailTypesReq("nosuchapp", ok))
	assert.Equal(t, http.StatusNotFound, httperror.Status(err))
}
