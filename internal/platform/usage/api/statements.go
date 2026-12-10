package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// The refusals of the statement reads.
const (
	CodeStatementNotFound = "STATEMENT_NOT_FOUND"
	CodePeriodInvalid     = "PERIOD_INVALID"
)

// StatementLineResponse is one meter's line.
type StatementLineResponse struct {
	ApplicationCode    string `json:"applicationCode"`
	Subdomain          string `json:"subdomain"`
	Meter              string `json:"meter"`
	MeterName          string `json:"meterName"`
	Unit               string `json:"unit"`
	Quantity           int64  `json:"quantity" doc:"Counted in the month, late entries included"`
	Entries            int64  `json:"entries"`
	LateQuantity       int64  `json:"lateQuantity" doc:"The part of quantity that arrived late (it happened in an earlier, closed month, or too far ahead)"`
	LateEntries        int64  `json:"lateEntries"`
	AdjustmentQuantity int64  `json:"adjustmentQuantity" doc:"The sum of the adjustments landed on this statement, apart from quantity"`
	Adjustments        int64  `json:"adjustments"`
}

// StatementResponse is a client's statement of a month.
type StatementResponse struct {
	ID               string                  `json:"id,omitempty" doc:"Set when CLOSED"`
	ClientID         string                  `json:"clientId"`
	ClientIdentifier string                  `json:"clientIdentifier"`
	Period           string                  `json:"period" doc:"YYYY-MM (UTC)"`
	Status           string                  `json:"status" enum:"OPEN,CLOSING,CLOSED"`
	ClosedAt         *time.Time              `json:"closedAt,omitempty"`
	Lines            []StatementLineResponse `json:"lines"`
}

type statementInput struct {
	ClientID string `path:"clientId" doc:"The client's id or identifier"`
	Period   string `path:"period" doc:"YYYY-MM"`
}

// statementFor reads the statement a caller may see: every line for an operator or billing
// reader (anchor, platform:admin:usage:view), or for an application's service account
// (platform:application-service:usage:view, bound to its applications) only the lines of its
// applications that serve the client, and only for a client it reaches.
func (s *State) statementFor(ctx context.Context, in *statementInput) (*StatementResponse, error) {
	ac := auth.FromContext(ctx)
	full := auth.CanViewUsage(ac) == nil
	if !full {
		if err := auth.CanReadOwnUsageStatements(ac); err != nil {
			return nil, err
		}
		if !ac.IsApplicationScoped() {
			return nil, usecase.Authorization("APPLICATION_SCOPE_REQUIRED",
				"an application's statement read is for a service account bound to its applications")
		}
	}
	period, ok := usage.ParsePeriod(in.Period)
	if !ok {
		return nil, usecase.Validation(CodePeriodInvalid, "period is YYYY-MM")
	}
	cl, err := usageops.FindClient(ctx, s.Clients, in.ClientID)
	if err != nil {
		return nil, err
	}
	var serving map[string]bool
	if !full {
		if serving, err = s.servingApps(ctx, ac, cl); err != nil {
			return nil, err
		}
	}
	st, err := s.Statements.Read(ctx, string(cl.ID), period, s.now())
	if err != nil {
		return nil, usecase.Internal("REPO", "statement read failed", err)
	}
	if st == nil {
		return nil, usecase.NotFound(CodeStatementNotFound, "no statement of "+in.Period+" for "+in.ClientID)
	}
	out := &StatementResponse{
		ID: st.ID, ClientID: st.ClientID, ClientIdentifier: cl.Identifier, Period: usage.Period(st.Period),
		Status: string(st.Status), ClosedAt: st.ClosedAt, Lines: []StatementLineResponse{},
	}
	for _, l := range st.Lines {
		if serving != nil && !serving[l.ApplicationID] {
			continue // another application's usage for the same client never crosses
		}
		out.Lines = append(out.Lines, StatementLineResponse{
			ApplicationCode: l.ApplicationCode, Subdomain: l.Subdomain, Meter: l.MeterCode, MeterName: l.MeterName, Unit: l.Unit,
			Quantity: l.Quantity, Entries: l.Entries, LateQuantity: l.LateQuantity, LateEntries: l.LateEntries,
			AdjustmentQuantity: l.AdjustmentQuantity, Adjustments: l.Adjustments,
		})
	}
	return out, nil
}

// servingApps are the caller's applications that serve the client (an enabled app_client_configs
// row); 403 CLIENT_FORBIDDEN when the caller does not reach the client or none of them serves it.
func (s *State) servingApps(ctx context.Context, ac *auth.AuthContext, cl *client.Client) (map[string]bool, error) {
	forbidden := usecase.Authorization(CodeClientForbidden, "this credential's applications do not serve the client "+cl.Identifier)
	if !ac.CanAccessClient(string(cl.ID)) {
		return nil, forbidden
	}
	cfgs, err := s.ClientConfigs.FindByClient(ctx, string(cl.ID))
	if err != nil {
		return nil, usecase.Internal("REPO", "application client lookup failed", err)
	}
	out := map[string]bool{}
	for _, c := range cfgs {
		if c.Enabled && ac.CanAccessApplication(string(c.ApplicationID)) {
			out[string(c.ApplicationID)] = true
		}
	}
	if len(out) == 0 {
		return nil, forbidden
	}
	return out, nil
}

func (s *State) getStatement(ctx context.Context, in *statementInput) (*apicommon.Out[StatementResponse], error) {
	st, err := s.statementFor(ctx, in)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[StatementResponse]{Body: *st}, nil
}

// StatementCSVColumns is the CSV header (docs/metering-spec.md section 6.1).
var StatementCSVColumns = []string{
	"period", "status", "client_id", "application_code", "subdomain", "meter", "unit", "quantity", "entries",
	"late_quantity", "late_entries", "adjustment_quantity", "adjustments",
}

type csvOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	ContentDigest      string `header:"Content-Digest"`
	SignatureManifest  string `header:"X-FC-Signature-Manifest"`
	Body               []byte
}

// registerStatementCSV mounts the CSV read by hand: its answer is text/csv.
func registerStatementCSV(g apiroute.Group, s *State) {
	huma.Register(g.API, huma.Operation{
		OperationID: "getUsageStatementCsv",
		Method:      http.MethodGet,
		Path:        "/api/usage/statements/{clientId}/{period}/csv",
		Summary:     "Get a client's usage statement of a month as CSV",
		Tags:        []string{g.Tag},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "The statement's lines, one row per meter, under the header " + strings.Join(StatementCSVColumns, ","),
				Content:     map[string]*huma.MediaType{"text/csv": {Schema: &huma.Schema{Type: "string"}}},
			},
		},
	}, s.statementCSV)
}

func (s *State) statementCSV(ctx context.Context, in *statementInput) (*csvOutput, error) {
	st, err := s.statementFor(ctx, in)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(StatementCSVColumns)
	for _, l := range st.Lines {
		_ = w.Write([]string{
			st.Period, st.Status, st.ClientID, csvSafe(l.ApplicationCode), csvSafe(l.Subdomain), csvSafe(l.Meter), csvSafe(l.Unit),
			strconv.FormatInt(l.Quantity, 10), strconv.FormatInt(l.Entries, 10),
			strconv.FormatInt(l.LateQuantity, 10), strconv.FormatInt(l.LateEntries, 10),
			strconv.FormatInt(l.AdjustmentQuantity, 10), strconv.FormatInt(l.Adjustments, 10),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, usecase.Internal("CSV", "statement CSV failed", err)
	}
	name := "usage-" + st.ClientIdentifier + "-" + st.Period + ".csv"
	body := buf.Bytes()
	out := &csvOutput{
		ContentType:        "text/csv; charset=utf-8",
		ContentDisposition: `attachment; filename="` + name + `"`,
		Body:               body,
	}
	if s.ExportSigner != nil {
		hdr := http.Header{}
		if _, err := s.ExportSigner.SetDownloadHeaders(hdr, name, "text/csv", body, pfs.ExportOptions{
			ClientID: st.ClientID,
			Purpose:  "usage-statement",
			IssuedAt: s.now(),
			Metadata: map[string]string{"period": st.Period, "status": st.Status},
		}); err != nil {
			return nil, usecase.Internal("SIGN", "statement CSV signing failed", err)
		}
		out.ContentDigest = hdr.Get(sdkfs.HeaderContentDigest)
		out.SignatureManifest = hdr.Get(sdkfs.HeaderSignatureManifest)
	}
	return out, nil
}

// csvSafe keeps a cell from being read as a formula by a spreadsheet. The values are codes and a
// unit an application synced ([a-z0-9-] codes; a unit is free text).
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// StatementSummary is a closed statement in the list.
type StatementSummary struct {
	ID               string    `json:"id"`
	ClientID         string    `json:"clientId"`
	ClientIdentifier string    `json:"clientIdentifier"`
	ClientName       string    `json:"clientName"`
	Period           string    `json:"period"`
	ClosedAt         time.Time `json:"closedAt"`
	Lines            int64     `json:"lines"`
}

// StatementsResponse is the list of closed statements (at most 1000).
type StatementsResponse struct {
	Statements []StatementSummary `json:"statements"`
}

type listStatementsInput struct {
	ClientID string `query:"clientId" doc:"Only this client's (its id or identifier)"`
	Period   string `query:"period" doc:"Only this month's, YYYY-MM"`
}

func (s *State) listStatements(ctx context.Context, in *listStatementsInput) (*apicommon.Out[StatementsResponse], error) {
	if err := auth.CanViewUsage(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	clientID, period, err := s.filters(ctx, in.ClientID, in.Period)
	if err != nil {
		return nil, err
	}
	rows, err := s.Statements.List(ctx, clientID, period)
	if err != nil {
		return nil, usecase.Internal("REPO", "statements list failed", err)
	}
	out := StatementsResponse{Statements: make([]StatementSummary, 0, len(rows))}
	for _, r := range rows {
		out.Statements = append(out.Statements, StatementSummary{
			ID: r.ID, ClientID: r.ClientID, ClientIdentifier: r.ClientIdentifier, ClientName: r.ClientName,
			Period: usage.Period(r.Period), ClosedAt: r.ClosedAt, Lines: r.Lines,
		})
	}
	return &apicommon.Out[StatementsResponse]{Body: out}, nil
}

// filters resolves the optional client and period filters of a list.
func (s *State) filters(ctx context.Context, client, period string) (*string, *time.Time, error) {
	var clientID *string
	var p *time.Time
	if c := strings.TrimSpace(client); c != "" {
		cl, err := usageops.FindClient(ctx, s.Clients, c)
		if err != nil {
			return nil, nil, err
		}
		id := string(cl.ID)
		clientID = &id
	}
	if v := strings.TrimSpace(period); v != "" {
		t, ok := usage.ParsePeriod(v)
		if !ok {
			return nil, nil, usecase.Validation(CodePeriodInvalid, "period is YYYY-MM")
		}
		p = &t
	}
	return clientID, p, nil
}

// AdjustmentRequest is the body of POST /api/usage/adjustments.
type AdjustmentRequest struct {
	ClientID  string `json:"clientId" doc:"The client's id or identifier"`
	Meter     string `json:"meter" doc:"The meter's code"`
	Quantity  int64  `json:"quantity" doc:"Non-zero, at most 1000000000000 either way; negative takes usage off"`
	Reason    string `json:"reason" doc:"1 to 500 characters"`
	ForPeriod string `json:"forPeriod,omitempty" doc:"The month corrected, YYYY-MM; the adjustment lands on its statement while that is open, else on the current month's"`
}

// AdjustmentResponse is an adjustment.
type AdjustmentResponse struct {
	ID               string    `json:"id"`
	ClientID         string    `json:"clientId"`
	ClientIdentifier string    `json:"clientIdentifier,omitempty"`
	Meter            string    `json:"meter"`
	Unit             string    `json:"unit,omitempty"`
	Quantity         int64     `json:"quantity"`
	Reason           string    `json:"reason,omitempty"`
	Period           string    `json:"period" doc:"The statement it lands on, YYYY-MM"`
	ForPeriod        *string   `json:"forPeriod,omitempty"`
	CreatedAt        time.Time `json:"createdAt,omitzero"`
	CreatedBy        string    `json:"createdBy,omitempty"`
}

// Adjusting is what the adjustment operation needs.
func (s *State) adjusting() usageops.Adjusting {
	return usageops.Adjusting{
		Adjustments: s.Adjustments, Statements: s.Statements, Meters: s.Meters, Clients: s.Clients,
		GraceDays: s.Config.WithDefaults().GraceDays, Now: s.now,
	}
}

func (s *State) recordAdjustment(ctx context.Context, req *apicommon.In[AdjustmentRequest]) (*apicommon.Out[AdjustmentResponse], error) {
	if err := auth.CanAdjustUsage(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	b := req.Body
	ev, err := usecaseop.Run(ctx, s.UoW, usageops.RecordAdjustment(s.adjusting()), usageops.RecordAdjustmentCommand{
		ClientID: b.ClientID, Meter: b.Meter, Quantity: b.Quantity, Reason: b.Reason, ForPeriod: b.ForPeriod,
	}, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[AdjustmentResponse]{Body: AdjustmentResponse{
		ID: ev.AdjustmentID, ClientID: ev.ClientID, Meter: ev.MeterCode, Quantity: ev.Quantity, Period: ev.Period, ForPeriod: ev.ForPeriod,
	}}, nil
}

// AdjustmentsResponse is the list of adjustments (at most 1000), newest first.
type AdjustmentsResponse struct {
	Adjustments []AdjustmentResponse `json:"adjustments"`
}

type listAdjustmentsInput struct {
	ClientID string `query:"clientId" doc:"Only this client's (its id or identifier)"`
	Period   string `query:"period" doc:"Only those landed on this month's statement, YYYY-MM"`
}

func (s *State) listAdjustments(ctx context.Context, in *listAdjustmentsInput) (*apicommon.Out[AdjustmentsResponse], error) {
	if err := auth.CanViewUsage(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	clientID, period, err := s.filters(ctx, in.ClientID, in.Period)
	if err != nil {
		return nil, err
	}
	rows, err := s.Adjustments.List(ctx, clientID, period)
	if err != nil {
		return nil, usecase.Internal("REPO", "adjustments list failed", err)
	}
	out := AdjustmentsResponse{Adjustments: make([]AdjustmentResponse, 0, len(rows))}
	for _, r := range rows {
		out.Adjustments = append(out.Adjustments, adjustmentResponse(r))
	}
	return &apicommon.Out[AdjustmentsResponse]{Body: out}, nil
}

func adjustmentResponse(r usage.AdjustmentRow) AdjustmentResponse {
	var forPeriod *string
	if r.ForPeriod != nil {
		p := usage.Period(*r.ForPeriod)
		forPeriod = &p
	}
	return AdjustmentResponse{
		ID: r.ID, ClientID: r.ClientID, ClientIdentifier: r.ClientIdentifier, Meter: r.MeterCode, Unit: r.MeterUnit,
		Quantity: r.Quantity, Reason: r.Reason, Period: usage.Period(r.Period), ForPeriod: forPeriod,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
	}
}
