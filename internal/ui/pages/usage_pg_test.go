//go:build integration

package pages

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	meterops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/api"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// Usage > Quotas against Postgres: list, set (through the API's operation), refuse a bad limit,
// remove; the operator's permissions and a person are required.
func TestUsageQuotasPage(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	appID := testpg.EnsureApplication(t, "usageui")
	_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier) VALUES ('clt_usageui0001', 'Usage UI', 'usageui') ON CONFLICT DO NOTHING`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `DELETE FROM usage_quotas WHERE client_id = 'clt_usageui0001'`)
	require.NoError(t, err)
	meters := meter.NewRepository(pool)
	_, err = usecaseop.Run(ctx, testpg.NewUoW(t), meterops.SyncMeters(meters), meterops.SyncMetersCommand{
		ApplicationID: appID, ApplicationCode: "usageui",
		Meters: []meterops.SyncMeterInput{{Code: "usageui:docs:page:rendered", Name: "Pages", Unit: "pages"}},
	}, testpg.TestEC())
	require.NoError(t, err)

	page := &UsageConsole{
		Quotas: usageops.Quotas{Quotas: usage.NewQuotaRepository(pool), Meters: meters, Clients: client.NewRepository(pool)},
		UoW:    testpg.NewUoW(t), Shell: shellForTest(),
	}
	const view, manage = "platform:admin:usage:view", "platform:admin:usage:manage"
	op := connUser(manage)

	rec := serveMounted(t, op, req{target: "/ui/usage/quotas"}, page)
	require.Equal(t, http.StatusOK, rec.Code)
	mustContain(t, rec.Body.String(), "Usage quotas", `id="usage-quota-form"`, "usageui:docs:page:rendered (pages)")

	rec = serveMounted(t, op, req{method: http.MethodPost, target: "/ui/usage/quotas", form: url.Values{
		"client": {"usageui"}, "meter": {"usageui:docs:page:rendered"}, "perDay": {"abc"},
	}}, page)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "A limit is a whole number")

	rec = serveMounted(t, op, req{method: http.MethodPost, target: "/ui/usage/quotas", form: url.Values{
		"client": {"usageui"}, "meter": {"usageui:docs:page:rendered"},
	}}, page)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "no window")
	assert.Contains(t, rec.Body.String(), "at least one window")

	rec = serveMounted(t, op, req{method: http.MethodPost, target: "/ui/usage/quotas", form: url.Values{
		"client": {"usageui"}, "meter": {"usageui:docs:page:rendered"}, "perDay": {"1500"},
	}}, page)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())

	q, err := page.Quotas.Quotas.FindByClientAndMeter(ctx, "clt_usageui0001", mustMeterID(t, meters, "usageui:docs:page:rendered"))
	require.NoError(t, err)
	require.NotNil(t, q)
	assert.Equal(t, int64(1500), *q.PerDay)

	// a reader sees the row without the form
	rec = serveMounted(t, connUser(view), req{target: "/ui/usage/quotas?client=usageui"}, page)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	mustContain(t, body, "Usage UI (usageui)", "1,500")
	assert.NotContains(t, body, `id="usage-quota-form"`)

	// a reader may not set; a service account may not, even with the permission
	rec = serveMounted(t, connUser(view), req{method: http.MethodPost, target: "/ui/usage/quotas/" + q.ID + "/remove"}, page)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	sa := connUser(manage)
	sa.PrincipalType = auth.PrincipalTypeService
	rec = serveMounted(t, sa, req{method: http.MethodPost, target: "/ui/usage/quotas/" + q.ID + "/remove"}, page)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = serveMounted(t, connUser("platform:messaging:event:view"), req{target: "/ui/usage/quotas"}, page)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = serveMounted(t, op, req{method: http.MethodPost, target: "/ui/usage/quotas/" + q.ID + "/remove"}, page)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	q, err = page.Quotas.Quotas.FindByID(ctx, q.ID)
	require.NoError(t, err)
	assert.Nil(t, q)
}

// Usage > Statements against Postgres: the open statement of the month, its CSV, and an
// adjustment recorded through the API's operation.
func TestUsageStatementsPage(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	appID := testpg.EnsureApplication(t, "usageui")
	_, err := pool.Exec(ctx, `INSERT INTO tnt_clients (id, name, identifier) VALUES ('clt_usageui0001', 'Usage UI', 'usageui') ON CONFLICT DO NOTHING`)
	require.NoError(t, err)
	for _, q := range []string{
		`DELETE FROM usage_entries WHERE client_id = 'clt_usageui0001'`,
		`DELETE FROM usage_counters WHERE client_id = 'clt_usageui0001'`,
		`DELETE FROM usage_adjustments WHERE client_id = 'clt_usageui0001'`,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	testpg.EnableApplicationForClient(t, appID, "clt_usageui0001")
	meters := meter.NewRepository(pool)
	_, err = usecaseop.Run(ctx, testpg.NewUoW(t), meterops.SyncMeters(meters), meterops.SyncMetersCommand{
		ApplicationID: appID, ApplicationCode: "usageui",
		Meters: []meterops.SyncMeterInput{{Code: "usageui:docs:page:rendered", Name: "Pages", Unit: "pages"}},
	}, testpg.TestEC())
	require.NoError(t, err)
	now := time.Now().UTC()
	ledger := usage.NewLedger(pool, 3)
	_, err = ledger.RecordTx(ctx, now, []usage.Entry{{
		ID: "ui1", ApplicationID: appID, ClientID: "clt_usageui0001", MeterID: mustMeterID(t, meters, "usageui:docs:page:rendered"),
		Quantity: 12, OccurredAt: now, CorrelationID: "c", RecordedBy: "prn_x",
	}})
	require.NoError(t, err)

	uow := testpg.NewUoW(t)
	clients := client.NewRepository(pool)
	page := &UsageConsole{
		Quotas: usageops.Quotas{Quotas: usage.NewQuotaRepository(pool), Meters: meters, Clients: clients},
		UoW:    uow,
		API: &usageapi.State{
			Apps: application.NewRepository(pool), ClientConfigs: application.NewClientConfigRepo(pool), Clients: clients,
			Meters: meters, Ledger: ledger, Statements: usage.NewStatements(pool), Adjustments: usage.NewAdjustments(pool),
			UoW: uow, Config: usage.Config{GraceDays: 3}.WithDefaults(),
		},
		Shell: shellForTest(),
	}
	period := usage.Period(now)
	target := "/ui/usage/statements?client=usageui&period=" + period
	reader := connUser("platform:admin:usage:view")

	rec := serveMounted(t, reader, req{target: target}, page)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	mustContain(t, body, "Usage statements", "usageui:docs:page:rendered", ">Open<", "Download CSV")
	assert.NotContains(t, body, `id="usage-adj-form"`, "a reader does not adjust")

	rec = serveMounted(t, reader, req{target: "/ui/usage/statements/csv?client=usageui&period=" + period}, page)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/csv; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Contains(t, rec.Body.String(), period+",OPEN,clt_usageui0001,usageui,docs,usageui:docs:page:rendered,pages,12,1,0,0,0,0")

	form := url.Values{"client": {"usageui"}, "period": {period}, "meter": {"usageui:docs:page:rendered"}, "quantity": {"-2"}, "reason": {"duplicate render"}}
	rec = serveMounted(t, reader, req{method: http.MethodPost, target: "/ui/usage/adjustments", form: form}, page)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	adjuster := connUser("platform:admin:usage:adjust")
	bad := url.Values{"client": {"usageui"}, "period": {period}, "meter": {"usageui:docs:page:rendered"}, "quantity": {"0"}, "reason": {"x"}}
	rec = serveMounted(t, adjuster, req{method: http.MethodPost, target: "/ui/usage/adjustments", form: bad}, page)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "quantity is non-zero")

	rec = serveMounted(t, adjuster, req{method: http.MethodPost, target: "/ui/usage/adjustments", form: form}, page)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	rec = serveMounted(t, adjuster, req{target: target}, page)
	require.Equal(t, http.StatusOK, rec.Code)
	mustContain(t, rec.Body.String(), "duplicate render", `id="usage-adj-form"`)
}

func mustMeterID(t *testing.T, meters *meter.Repository, code string) string {
	t.Helper()
	m, err := meters.FindByCode(context.Background(), code)
	require.NoError(t, err)
	require.NotNil(t, m)
	return m.ID
}
