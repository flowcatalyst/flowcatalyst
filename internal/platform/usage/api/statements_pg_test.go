//go:build integration

package api

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
)

const (
	permAppView = "platform:application-service:usage:view"
	permAdjust  = "platform:admin:usage:adjust"
)

func readStatement(t *testing.T, f *fixture, ac *auth.AuthContext, clientID, period string) (StatementResponse, error) {
	t.Helper()
	out, err := f.s.getStatement(ctxOf(ac), &statementInput{ClientID: clientID, Period: period})
	if err != nil {
		return StatementResponse{}, err
	}
	return out.Body, nil
}

func meters(lines []StatementLineResponse) map[string][3]int64 {
	out := map[string][3]int64{}
	for _, l := range lines {
		out[l.Meter] = [3]int64{l.Quantity, l.LateQuantity, l.AdjustmentQuantity}
	}
	return out
}

// A month's statement from open to closed, against a scratch database (the close job closes
// periods for every client, so it must not run on the shared one).
func TestStatements_OpenCloseAndNeverChange(t *testing.T) {
	ctx := context.Background()
	f := newFixtureOn(t, testpg.ScratchDB(t, "usage_statements"))
	// The world: the 1st of next month, 10:00 UTC. The month before (the real current one) is
	// open until the 4th.
	period := usage.MonthStart(time.Now())
	label := usage.Period(period)
	f.now = period.AddDate(0, 1, 0).Add(10 * time.Hour)
	lastDay := f.now.Add(-12 * time.Hour)

	alphaSA := serviceAccount([]string{f.alpha}, PermIngest, permAppView)
	betaSA := serviceAccount([]string{f.beta}, PermIngest, permAppView)
	assert.Equal(t, []string{"SUCCESS/ACCEPTED", "SUCCESS/ACCEPTED"}, codes(ingest(t, f, alphaSA,
		item("s1", f.shipped.Code, "5", lastDay, "usageacme"), item("s2", f.shipped.Code, "2", lastDay, "usageacme"))))
	assert.Equal(t, []string{"SUCCESS/ACCEPTED"}, codes(ingest(t, f, betaSA, item("s3", f.betaMeter.Code, "40", lastDay, "usageacme"))))

	adj, err := f.s.recordAdjustment(ctxOf(operator(permAdjust)), &apicommon.In[AdjustmentRequest]{Body: AdjustmentRequest{
		ClientID: "usageacme", Meter: f.shipped.Code, Quantity: -1, Reason: "one shipment was a test", ForPeriod: label,
	}})
	require.NoError(t, err)
	assert.Equal(t, label, adj.Body.Period, "lands on the period it corrects while that is open")

	// open: the operator sees every line, an application its own
	st, err := readStatement(t, f, operator(permView), "usageacme", label)
	require.NoError(t, err)
	assert.Equal(t, "OPEN", st.Status)
	assert.Equal(t, map[string][3]int64{f.shipped.Code: {7, 0, -1}, f.betaMeter.Code: {40, 0, 0}}, meters(st.Lines))
	st, err = readStatement(t, f, alphaSA, f.acme, label)
	require.NoError(t, err)
	assert.Equal(t, map[string][3]int64{f.shipped.Code: {7, 0, -1}}, meters(st.Lines), "only alpha's lines")
	st, err = readStatement(t, f, betaSA, "usageacme", label)
	require.NoError(t, err)
	assert.Equal(t, map[string][3]int64{f.betaMeter.Code: {40, 0, 0}}, meters(st.Lines), "only beta's lines")

	// confinement of the read
	_, err = readStatement(t, f, alphaSA, "usageglobex", label)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "alpha does not serve globex")
	_, err = readStatement(t, f, alphaSA, "usageinitech", label)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "alpha's enablement for initech is off")
	allApps := serviceAccount(nil, permAppView)
	allApps.AllApplications = true
	_, err = readStatement(t, f, allApps, "usageacme", label)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "an account bound to no application")
	_, err = readStatement(t, f, serviceAccount([]string{f.alpha}, PermIngest), "usageacme", label)
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "the read needs its permission")
	_, err = f.s.listStatements(ctxOf(alphaSA), &listStatementsInput{})
	assert.Equal(t, http.StatusForbidden, httperror.Status(err), "the list is the operator's")
	_, err = readStatement(t, f, operator(permView), "usageacme", usage.Period(f.now.AddDate(0, 1, 0)))
	assert.Equal(t, http.StatusNotFound, httperror.Status(err), "a period that has not started")
	_, err = readStatement(t, f, operator(permView), "usageacme", "2026-13")
	assert.Equal(t, http.StatusBadRequest, httperror.Status(err))

	// the close job, on the 4th
	closeAt := usage.CloseAt(period, 3).Add(time.Minute)
	closer := &usageops.Closer{
		Statements: f.s.Statements, Clients: client.NewRepository(f.pool), UoW: f.s.UoW,
		Config: usage.Config{GraceDays: 3}, Now: func() time.Time { return closeAt },
	}
	written, err := closer.Pass(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, written, "acme only: no usage, no statement")
	written, err = closer.Pass(ctx)
	require.NoError(t, err)
	assert.Zero(t, written, "once")

	st, err = readStatement(t, f, operator(permView), "usageacme", label)
	require.NoError(t, err)
	assert.Equal(t, "CLOSED", st.Status)
	require.NotEmpty(t, st.ID)
	assert.Equal(t, map[string][3]int64{f.shipped.Code: {7, 0, -1}, f.betaMeter.Code: {40, 0, 0}}, meters(st.Lines))

	var events int
	require.NoError(t, f.pool.QueryRow(ctx, `SELECT count(*) FROM msg_events WHERE type = $1 AND subject = $2`,
		usageops.StatementClosedType, "platform.usage.statement."+st.ID).Scan(&events))
	assert.Equal(t, 1, events)

	// after the close: a late entry of the closed month and a correction of it land on the open one
	f.now = closeAt.Add(time.Hour)
	assert.Equal(t, []string{"SUCCESS/ACCEPTED"}, codes(ingest(t, f, alphaSA, item("s4", f.shipped.Code, "3", lastDay, "usageacme"))))
	adj, err = f.s.recordAdjustment(ctxOf(operator(permAdjust)), &apicommon.In[AdjustmentRequest]{Body: AdjustmentRequest{
		ClientID: "usageacme", Meter: f.shipped.Code, Quantity: 2, Reason: "missed", ForPeriod: label,
	}})
	require.NoError(t, err)
	current := usage.Period(f.now)
	assert.Equal(t, current, adj.Body.Period)
	require.NotNil(t, adj.Body.ForPeriod)
	assert.Equal(t, label, *adj.Body.ForPeriod)

	st, err = readStatement(t, f, operator(permView), "usageacme", label)
	require.NoError(t, err)
	assert.Equal(t, map[string][3]int64{f.shipped.Code: {7, 0, -1}, f.betaMeter.Code: {40, 0, 0}}, meters(st.Lines), "closed never changes")
	st, err = readStatement(t, f, operator(permView), "usageacme", current)
	require.NoError(t, err)
	assert.Equal(t, "OPEN", st.Status)
	assert.Equal(t, map[string][3]int64{f.shipped.Code: {3, 3, 2}}, meters(st.Lines), "late, marked, and the correction apart")

	// the CSV, confined like the JSON
	csv, err := f.s.statementCSV(ctxOf(betaSA), &statementInput{ClientID: "usageacme", Period: label})
	require.NoError(t, err)
	assert.Equal(t, "text/csv; charset=utf-8", csv.ContentType)
	rows := strings.Split(strings.TrimSpace(string(csv.Body)), "\n")
	require.Len(t, rows, 2)
	assert.Equal(t, strings.Join(StatementCSVColumns, ","), rows[0])
	assert.Equal(t, label+",CLOSED,"+f.acme+",usagebeta,docs,"+f.betaMeter.Code+",pages,40,1,0,0,0,0", rows[1])

	list, err := f.s.listStatements(ctxOf(operator(permView)), &listStatementsInput{ClientID: "usageacme"})
	require.NoError(t, err)
	require.Len(t, list.Body.Statements, 1)
	assert.Equal(t, int64(2), list.Body.Statements[0].Lines)

	adjs, err := f.s.listAdjustments(ctxOf(operator(permView)), &listAdjustmentsInput{ClientID: "usageacme"})
	require.NoError(t, err)
	assert.Len(t, adjs.Body.Adjustments, 2)
}

func TestAdjustments_Refusals(t *testing.T) {
	f := newFixture(t)
	body := AdjustmentRequest{ClientID: "usageacme", Meter: f.shipped.Code, Quantity: 1, Reason: "r"}
	do := func(ac *auth.AuthContext, b AdjustmentRequest) error {
		_, err := f.s.recordAdjustment(ctxOf(ac), &apicommon.In[AdjustmentRequest]{Body: b})
		return err
	}
	op := operator(permAdjust)
	for name, c := range map[string]struct {
		mutate func(*AdjustmentRequest)
		want   int
	}{
		"zero":            {func(b *AdjustmentRequest) { b.Quantity = 0 }, http.StatusBadRequest},
		"too large":       {func(b *AdjustmentRequest) { b.Quantity = -usage.MaxAdjustment - 1 }, http.StatusBadRequest},
		"no reason":       {func(b *AdjustmentRequest) { b.Reason = " " }, http.StatusBadRequest},
		"a long reason":   {func(b *AdjustmentRequest) { b.Reason = strings.Repeat("x", 501) }, http.StatusBadRequest},
		"a bad period":    {func(b *AdjustmentRequest) { b.ForPeriod = "2026-1" }, http.StatusBadRequest},
		"a future period": {func(b *AdjustmentRequest) { b.ForPeriod = usage.Period(f.now.AddDate(0, 2, 0)) }, http.StatusBadRequest},
		"no such meter":   {func(b *AdjustmentRequest) { b.Meter = "usagealpha:x:y:z" }, http.StatusNotFound},
		"no such client":  {func(b *AdjustmentRequest) { b.ClientID = "nosuch" }, http.StatusNotFound},
	} {
		b := body
		c.mutate(&b)
		assert.Equal(t, c.want, httperror.Status(do(op, b)), name)
	}
	sa := serviceAccount([]string{f.alpha}, permAdjust)
	assert.Equal(t, http.StatusForbidden, httperror.Status(do(sa, body)), "never a service account")
	assert.Equal(t, http.StatusForbidden, httperror.Status(do(operator(permView), body)), "view does not adjust")
	assert.NoError(t, do(op, body))
}

func TestStatementCSV_SignedExportHeaders(t *testing.T) {
	f := newFixture(t)
	period := usage.MonthStart(f.now)
	label := usage.Period(period)

	edKey, err := sdkfs.GenerateEd25519Key("usage-ed-1")
	require.NoError(t, err)
	edPEM, err := edKey.MarshalPrivateKeyPEM()
	require.NoError(t, err)
	signer, err := pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:          "https://fc.example.test",
		ClassicalKeyPEM: string(edPEM),
		ClassicalKeyID:  "usage-ed-1",
	})
	require.NoError(t, err)
	f.s.ExportSigner = signer

	out, err := f.s.statementCSV(ctxOf(operator(permView)), &statementInput{ClientID: "usageacme", Period: label})
	require.NoError(t, err)
	assert.Equal(t, "text/csv; charset=utf-8", out.ContentType)
	assert.NotEmpty(t, out.ContentDigest)
	assert.NotEmpty(t, out.SignatureManifest)

	envBytes, err := sdkfs.ParseManifestHeader(out.SignatureManifest)
	require.NoError(t, err)
	vm, err := sdkfs.VerifyFile(context.Background(), signer.PublicKeySet(), envBytes, "usage-usageacme-"+label+".csv", bytes.NewReader(out.Body), sdkfs.VerifyOptions{
		ExpectedIssuer:   "https://fc.example.test",
		ExpectedClientID: f.acme,
		ExpectedPurpose:  "usage-statement",
	})
	require.NoError(t, err)
	assert.Equal(t, label, vm.Payload.Metadata["period"])
	assert.Equal(t, "OPEN", vm.Payload.Metadata["status"])
}
