//go:build integration

package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

const (
	permCheck  = "platform:application-service:usage:check"
	permView   = "platform:admin:usage:view"
	permManage = "platform:admin:usage:manage"
)

func setQuota(t *testing.T, f *fixture, ac *auth.AuthContext, body SetQuotaRequest) (string, error) {
	t.Helper()
	out, err := f.s.setQuota(ctxOf(ac), &apicommon.In[SetQuotaRequest]{Body: body})
	if err != nil {
		return "", err
	}
	return out.Body.ID, nil
}

func check(t *testing.T, f *fixture, ac *auth.AuthContext, meter string, qty int64, client string) (CheckResponse, error) {
	t.Helper()
	out, err := f.s.check(ctxOf(ac), &apicommon.In[CheckRequest]{Body: CheckRequest{Meter: meter, Quantity: qty, ClientCode: client}})
	if err != nil {
		return CheckResponse{}, err
	}
	return out.Body, nil
}

func TestQuotas_SetListReplaceRemove(t *testing.T) {
	f := newFixture(t)
	op := operator(permManage)
	id, err := setQuota(t, f, op, SetQuotaRequest{ClientID: "usageacme", Meter: f.shipped.Code, PerMonth: new(int64(100))})
	require.NoError(t, err)

	// set again: the same row, replaced
	id2, err := setQuota(t, f, op, SetQuotaRequest{ClientID: f.acme, Meter: f.shipped.Code, PerHour: new(int64(5)), PerDay: new(int64(50))})
	require.NoError(t, err)
	assert.Equal(t, id, id2)

	list, err := f.s.listQuotas(ctxOf(operator(permView)), &listQuotasInput{ClientID: "usageacme"})
	require.NoError(t, err)
	require.Len(t, list.Body.Quotas, 1)
	q := list.Body.Quotas[0]
	assert.Equal(t, f.shipped.Code, q.Meter)
	assert.Equal(t, "usageacme", q.ClientIdentifier)
	assert.Equal(t, new(int64(5)), q.PerHour)
	assert.Nil(t, q.PerMonth, "replaced, not merged")

	_, err = f.s.removeQuota(ctxOf(op), &quotaIDInput{ID: id})
	require.NoError(t, err)
	_, err = f.s.removeQuota(ctxOf(op), &quotaIDInput{ID: id})
	assert.Equal(t, http.StatusNotFound, httperror.Status(err))

	var events int
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM msg_events WHERE type LIKE 'platform:usage:quota:%' AND subject = $1`, "platform.usage.quota."+id).Scan(&events))
	assert.Equal(t, 3, events, "two sets and a removal")
}

func TestQuotas_Refusals(t *testing.T) {
	f := newFixture(t)
	op := operator(permManage)
	for name, c := range map[string]struct {
		body SetQuotaRequest
		want int
	}{
		"no window":      {SetQuotaRequest{ClientID: "usageacme", Meter: f.shipped.Code}, http.StatusBadRequest},
		"zero":           {SetQuotaRequest{ClientID: "usageacme", Meter: f.shipped.Code, PerDay: new(int64(0))}, http.StatusBadRequest},
		"no such meter":  {SetQuotaRequest{ClientID: "usageacme", Meter: "usagealpha:a:b:c", PerDay: new(int64(1))}, http.StatusNotFound},
		"no such client": {SetQuotaRequest{ClientID: "nosuch", Meter: f.shipped.Code, PerDay: new(int64(1))}, http.StatusNotFound},
	} {
		_, err := setQuota(t, f, op, c.body)
		assert.Equal(t, c.want, httperror.Status(err), name)
	}

	body := SetQuotaRequest{ClientID: "usageacme", Meter: f.shipped.Code, PerDay: new(int64(1))}
	// an operator act: never a service account's, whatever it holds, never below anchor
	sa := serviceAccount([]string{f.alpha}, permManage)
	_, err := setQuota(t, f, sa, body)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "a service account with the permission")
	clientOp := operator(permManage)
	clientOp.Scope, clientOp.Clients = auth.ScopeClient, []string{f.acme}
	_, err = setQuota(t, f, clientOp, body)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "a client-scoped user")
	_, err = setQuota(t, f, operator(permView), body)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "view does not manage")

	// the application-service role's permissions read nothing of the operator's
	_, err = f.s.listQuotas(ctxOf(serviceAccount([]string{f.alpha}, PermIngest, permCheck)), &listQuotasInput{})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
	_, err = f.s.listMeters(ctxOf(serviceAccount([]string{f.alpha}, PermIngest, permCheck)), &listMetersInput{})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))
}

func TestCheck_AgainstTheCounters(t *testing.T) {
	f := newFixture(t)
	sa := serviceAccount([]string{f.alpha}, PermIngest, permCheck)

	// no quota: allowed, nothing else
	r, err := check(t, f, sa, f.shipped.Code, 1, "usageacme")
	require.NoError(t, err)
	assert.Equal(t, CheckResponse{Outcome: "ALLOWED", Meter: f.shipped.Code, Quantity: 1}, r)

	_, err = setQuota(t, f, operator(permManage), SetQuotaRequest{ClientID: "usageacme", Meter: f.shipped.Code, PerHour: new(int64(10)), PerMonth: new(int64(12))})
	require.NoError(t, err)
	ingest(t, f, sa, item("k1", f.shipped.Code, "9", f.now, "usageacme"))

	r, err = check(t, f, sa, f.shipped.Code, 1, "usageacme")
	require.NoError(t, err)
	assert.Equal(t, "ALLOWED", r.Outcome)
	assert.Equal(t, "HOUR", r.Window)
	assert.Equal(t, new(int64(0)), r.Remaining)

	r, err = check(t, f, sa, f.shipped.Code, 2, "usageacme")
	require.NoError(t, err)
	assert.Equal(t, "EXCEEDED", r.Outcome)
	assert.Equal(t, "HOUR", r.Window, "only the hour is exceeded (9 + 2 > 10, 9 + 2 <= 12)")
	assert.Equal(t, new(int64(9)), r.Used)
	assert.Equal(t, new(int64(10)), r.Quota)

	r, err = check(t, f, sa, f.shipped.Code, 4, "usageacme")
	require.NoError(t, err)
	assert.Equal(t, "MONTH", r.Window, "hour and month exceeded: the month ends last")
	require.NotNil(t, r.WindowEndsAt)

	// another meter has no quota
	r, err = check(t, f, sa, f.bytes.Code, 1000, "usageacme")
	require.NoError(t, err)
	assert.Equal(t, "ALLOWED", r.Outcome)
}

func TestCheck_Confinement(t *testing.T) {
	f := newFixture(t)
	sa := serviceAccount([]string{f.alpha}, permCheck)
	for name, c := range map[string]struct {
		meter, client string
		qty           int64
		status        int
		code          string
	}{
		"another application's meter":             {f.betaMeter.Code, "usageacme", 1, http.StatusForbidden, CodeMeterNotOwned},
		"no such meter":                           {"usagealpha:x:y:z", "usageacme", 1, http.StatusNotFound, CodeMeterNotFound},
		"no such client":                          {f.shipped.Code, "nosuch", 1, http.StatusNotFound, CodeClientNotFound},
		"a client the application does not serve": {f.shipped.Code, "usageglobex", 1, http.StatusForbidden, CodeClientForbidden},
		"a quantity out of bounds":                {f.shipped.Code, "usageacme", 0, http.StatusBadRequest, CodeInvalidCheck},
		"a malformed meter":                       {"nope", "usageacme", 1, http.StatusBadRequest, CodeInvalidCheck},
	} {
		_, err := check(t, f, sa, c.meter, c.qty, c.client)
		assert.Equal(t, c.status, httperror.Status(err), name)
		if ue, ok := httperror.As(err); assert.True(t, ok, name) {
			assert.Equal(t, c.code, ue.Code, name)
		}
	}
	_, err := check(t, f, serviceAccount([]string{f.alpha}, PermIngest), f.shipped.Code, 1, "usageacme")
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "the check needs its own permission")
}
