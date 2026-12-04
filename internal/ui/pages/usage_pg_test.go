//go:build integration

package pages

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	meterops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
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

func mustMeterID(t *testing.T, meters *meter.Repository, code string) string {
	t.Helper()
	m, err := meters.FindByCode(context.Background(), code)
	require.NoError(t, err)
	require.NotNil(t, m)
	return m.ID
}
