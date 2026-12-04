//go:build integration

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
)

func item(id, meter string, qty string, at time.Time, client string) UsageItem {
	return UsageItem{
		ID: id, Meter: meter, Quantity: json.RawMessage(qty), OccurredAt: at.Format(time.RFC3339Nano),
		ClientCode: client, CorrelationID: "corr-" + id,
	}
}

func ingest(t *testing.T, f *fixture, ac *auth.AuthContext, items ...UsageItem) []UsageResult {
	t.Helper()
	out, err := f.s.ingest(ctxOf(ac), &apicommon.In[UsageBatchRequest]{Body: UsageBatchRequest{Items: items}})
	require.NoError(t, err)
	require.Len(t, out.Body.Results, len(items))
	return out.Body.Results
}

func codes(rs []UsageResult) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Status + "/" + r.Code
	}
	return out
}

func TestIngest_CountsOnceAndAnswersEachItem(t *testing.T) {
	f := newFixture(t)
	sa := serviceAccount([]string{f.alpha}, PermIngest)
	shipped := f.shipped.Code
	rs := ingest(t, f, sa,
		item("u1", shipped, "3", f.now, "usageacme"),
		item("u2", shipped, "4", f.now, f.acme), // the clt_ id is accepted too
		item("u1", shipped, "3", f.now, "usageacme"),
	)
	assert.Equal(t, []string{"SUCCESS/ACCEPTED", "SUCCESS/ACCEPTED", "SUCCESS/DUPLICATE"}, codes(rs))
	assert.Equal(t, "u1", rs[0].ID)

	// the outbox delivers the first again: a duplicate, nothing added
	rs = ingest(t, f, sa, item("u1", shipped, "3", f.now, "usageacme"))
	assert.Equal(t, []string{"SUCCESS/DUPLICATE"}, codes(rs))

	cur, err := f.s.Ledger.Current(context.Background(), f.acme, f.shipped.ID, f.now)
	require.NoError(t, err)
	assert.Equal(t, int64(7), cur[usage.WindowMonth])
	assert.Equal(t, int64(7), cur[usage.WindowHour])
}

func TestIngest_Refusals(t *testing.T) {
	f := newFixture(t)
	sa := serviceAccount([]string{f.alpha}, PermIngest)
	shipped := f.shipped.Code
	old := f.now.AddDate(0, 0, -(usage.DefaultRetentionDays + 1))
	cases := map[string]struct {
		it   UsageItem
		want string
	}{
		"another application's meter":             {item("r1", f.betaMeter.Code, "1", f.now, "usageacme"), "FORBIDDEN/METER_NOT_OWNED"},
		"an application with no such meter":       {item("r2", "usagealpha:a:b:c", "1", f.now, "usageacme"), "BAD_REQUEST/METER_NOT_FOUND"},
		"an application that does not exist":      {item("r3", "nosuchapp:a:b:c", "1", f.now, "usageacme"), "FORBIDDEN/METER_NOT_OWNED"},
		"no such client":                          {item("r4", shipped, "1", f.now, "nosuchclient"), "BAD_REQUEST/CLIENT_NOT_FOUND"},
		"a client the application does not serve": {item("r5", shipped, "1", f.now, "usageglobex"), "FORBIDDEN/CLIENT_FORBIDDEN"},
		"a client whose enablement is off":        {item("r6", shipped, "1", f.now, "usageinitech"), "FORBIDDEN/CLIENT_FORBIDDEN"},
		"no client":                               {item("r7", shipped, "1", f.now, ""), "BAD_REQUEST/INVALID_ITEM"},
		"zero":                                    {item("r8", shipped, "0", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"negative":                                {item("r9", shipped, "-2", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"a fraction":                              {item("r10", shipped, "1.5", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"an exponent":                             {item("r11", shipped, "1e3", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"a string":                                {item("r12", shipped, `"3"`, f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"over the bound":                          {item("r13", shipped, "1000000000001", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"no quantity":                             {item("r14", shipped, "", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"a malformed meter":                       {item("r15", "usagealpha:a:b", "1", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"a malformed id":                          {item("r 16", shipped, "1", f.now, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"older than the ledger holds":             {item("r17", shipped, "1", old, "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
		"more than 31 days ahead":                 {item("r18", shipped, "1", f.now.AddDate(0, 0, 32), "usageacme"), "BAD_REQUEST/INVALID_ITEM"},
	}
	for name, c := range cases {
		rs := ingest(t, f, sa, c.it)
		assert.Equal(t, c.want, rs[0].Status+"/"+rs[0].Code, name)
		assert.True(t, strings.HasPrefix(rs[0].Error, rs[0].Code+": "), "%s: the error names the code: %q", name, rs[0].Error)
	}
	other := item("r19", shipped, "1", f.now, "usageacme")
	other.CorrelationID = ""
	assert.Equal(t, []string{"BAD_REQUEST/INVALID_ITEM"}, codes(ingest(t, f, sa, other)))
	other = item("r20", shipped, "1", f.now, "usageacme")
	other.Reference = strings.Repeat("x", 201)
	assert.Equal(t, []string{"BAD_REQUEST/INVALID_ITEM"}, codes(ingest(t, f, sa, other)))

	// nothing was counted
	cur, err := f.s.Ledger.Current(context.Background(), f.acme, f.shipped.ID, f.now)
	require.NoError(t, err)
	assert.Zero(t, cur[usage.WindowMonth])
}

// A client-scoped caller (not an anchor) reaches only its own clients.
func TestIngest_ACallerReachesOnlyItsClients(t *testing.T) {
	f := newFixture(t)
	sa := serviceAccount([]string{f.beta}, PermIngest)
	sa.Scope, sa.Clients = auth.ScopeClient, []string{f.globex}
	rs := ingest(t, f, sa,
		item("c1", f.betaMeter.Code, "1", f.now, "usageglobex"),
		item("c2", f.betaMeter.Code, "1", f.now, "usageacme"))
	assert.Equal(t, []string{"SUCCESS/ACCEPTED", "FORBIDDEN/CLIENT_FORBIDDEN"}, codes(rs))
}

func TestIngest_PermissionAndBatchSize(t *testing.T) {
	f := newFixture(t)
	_, err := f.s.ingest(ctxOf(serviceAccount([]string{f.alpha}, "platform:messaging:batch:push-write")),
		&apicommon.In[UsageBatchRequest]{Body: UsageBatchRequest{}})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err))

	items := make([]UsageItem, MaxBatchItems+1)
	for i := range items {
		items[i] = item(fmt.Sprintf("b%d", i), f.shipped.Code, "1", f.now, "usageacme")
	}
	_, err = f.s.ingest(ctxOf(serviceAccount([]string{f.alpha}, PermIngest)), &apicommon.In[UsageBatchRequest]{Body: UsageBatchRequest{Items: items}})
	assert.Equal(t, http.StatusBadRequest, httperror.Status(err))
}

// An empty request records nothing and answers an empty list.
func TestIngest_Empty(t *testing.T) {
	f := newFixture(t)
	out, err := f.s.ingest(ctxOf(serviceAccount([]string{f.alpha}, PermIngest)), &apicommon.In[UsageBatchRequest]{})
	require.NoError(t, err)
	assert.Empty(t, out.Body.Results)
}
