package pages

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Usage > Statements (docs/metering-spec.md section 6.3): pick a client and a month; the
// statement's lines, open or closed, the CSV, the month's adjustments and the form to record one.
// The closed statements of the month are listed when no client is picked.

// usageAdjustmentForm is the adjustment form as typed, with its error.
type usageAdjustmentForm struct {
	Meter, Quantity, Reason, ForPeriod string
	Err                                string
}

type usageStatementsView struct {
	Client, Period string
	Statement      *usageapi.StatementResponse
	Closed         []usageapi.StatementSummary
	Adjustments    []usageapi.AdjustmentResponse
	Adjust         bool
	Form           usageAdjustmentForm
	Error          string
}

func (h *UsageConsole) statementsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := auth.CanViewUsage(auth.FromContext(ctx)); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	q := r.URL.Query()
	client, period := strings.TrimSpace(q.Get("client")), strings.TrimSpace(q.Get("period"))
	h.renderStatements(w, r, http.StatusOK, h.statementsView(ctx, client, period, usageAdjustmentForm{ForPeriod: period}))
}

func (h *UsageConsole) statementsView(ctx context.Context, client, period string, form usageAdjustmentForm) usageStatementsView {
	if period == "" {
		period = usage.Period(time.Now())
	}
	v := usageStatementsView{Client: client, Period: period, Adjust: auth.CanAdjustUsage(auth.FromContext(ctx)) == nil, Form: form}
	if client == "" {
		closed, err := h.API.ListStatements(ctx, "", period)
		if err != nil {
			v.Error = usageErrorText(err)
		}
		v.Closed = closed
		return v
	}
	st, err := h.API.ReadStatement(ctx, client, period)
	switch ue := usecase.AsError(err); {
	case err == nil:
		v.Statement = &st
	case ue != nil && ue.Code == usageapi.CodeStatementNotFound:
		// no usage: the page says so
	default:
		v.Error = usageErrorText(err)
		return v
	}
	if v.Adjustments, err = h.API.ListAdjustments(ctx, client, period); err != nil {
		v.Error = usageErrorText(err)
	}
	return v
}

// usageErrorText is an error a reader may see: the message of an expected one, a fixed text
// otherwise.
func usageErrorText(err error) string {
	if ue := usecase.AsError(err); ue != nil && ue.Kind != usecase.KindInternal {
		return ue.Message
	}
	return "The statement could not be read."
}

func (h *UsageConsole) renderStatements(w http.ResponseWriter, r *http.Request, status int, v usageStatementsView) {
	h.Shell.RenderStatus(w, r, status, shell.Page{Title: "Usage statements", Path: usageStatementsPath}, usageStatementsPage(v))
}

func (h *UsageConsole) statementCSV(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	body, disposition, err := h.API.StatementCSV(ctx, q.Get("client"), q.Get("period"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body) //nolint:gosec // G705: a CSV download (text/csv, attachment, nosniff), never rendered as HTML
}

func (h *UsageConsole) recordAdjustment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := auth.CanAdjustUsage(auth.FromContext(ctx)); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	client, period := strings.TrimSpace(r.PostFormValue("client")), strings.TrimSpace(r.PostFormValue("period"))
	form := usageAdjustmentForm{
		Meter: strings.TrimSpace(r.PostFormValue("meter")), Quantity: strings.TrimSpace(r.PostFormValue("quantity")),
		Reason: r.PostFormValue("reason"), ForPeriod: strings.TrimSpace(r.PostFormValue("forPeriod")),
	}
	qty, err := strconv.ParseInt(form.Quantity, 10, 64)
	if err != nil {
		form.Err = "The quantity is a whole number, negative to take usage off."
		h.renderStatements(w, r, http.StatusBadRequest, h.statementsView(ctx, client, period, form))
		return
	}
	_, err = h.API.RecordAdjustment(ctx, usageapi.AdjustmentRequest{
		ClientID: client, Meter: form.Meter, Quantity: qty, Reason: form.Reason, ForPeriod: form.ForPeriod,
	})
	if err != nil {
		if ue := usecase.AsError(err); ue != nil && ue.Kind != usecase.KindInternal && ue.Kind != usecase.KindAuthorization {
			form.Err = ue.Message
			h.renderStatements(w, r, http.StatusBadRequest, h.statementsView(ctx, client, period, form))
			return
		}
		h.Shell.Fail(w, r, err)
		return
	}
	h.Shell.SetFlash(w, flashUsageAdjustmentRecorded)
	http.Redirect(w, r, usageStatementURL(client, period), http.StatusSeeOther)
}

func usageStatementURL(client, period string) string {
	return usageStatementsPath + "?" + url.Values{"client": {client}, "period": {period}}.Encode()
}

func usageCSVURL(client, period string) string {
	return usageStatementsPath + "/csv?" + url.Values{"client": {client}, "period": {period}}.Encode()
}
