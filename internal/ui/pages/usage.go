package pages

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	usageapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/api"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// The Usage pages (docs/metering-spec.md sections 5.1 and 6.3). Usage > Quotas lists the quotas,
// sets one (client, meter, a limit per UTC hour, day and month) and removes one, through the
// same operations as the API (anchor scope, platform:admin:usage:manage, a person, the event and
// the audit record).

const (
	usagePath           = "/ui/usage"
	usageQuotasPath     = usagePath + "/quotas"
	usageStatementsPath = usagePath + "/statements"
)

// UsageConsole is the Usage pages (/ui/usage/...). Reading needs anchor scope and
// platform:admin:usage:view (manage and adjust imply it); setting and removing a quota need
// platform:admin:usage:manage and a person.
type UsageConsole struct {
	Quotas usageops.Quotas
	UoW    *usecasepgx.UnitOfWork
	// API is the metering routes' state: the Statements page reads and records through the
	// routes' own code (usageapi.State's exported methods).
	API   *usageapi.State
	Shell *shell.Shell
}

// Mount registers the pages' routes (POSTs behind parseForm).
func (h *UsageConsole) Mount(r chi.Router) {
	r.Get("/usage", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, usageQuotasPath, http.StatusFound) })
	r.Get("/usage/quotas", h.quotasPage)
	post := r.With(parseForm)
	post.Post("/usage/quotas", h.setQuota)
	post.Post("/usage/quotas/{id}/remove", h.removeQuota)
	r.Get("/usage/statements", h.statementsPage)
	r.Get("/usage/statements/csv", h.statementCSV)
	post.Post("/usage/adjustments", h.recordAdjustment)
}

type usageQuotaRow struct {
	ID, Client, ClientID, Meter, MeterName, Unit string
	PerHour, PerDay, PerMonth                    string
}

// usageQuotaForm is the set form as typed, with its error.
type usageQuotaForm struct {
	Client, Meter, PerHour, PerDay, PerMonth string
	Err                                      string
}

type usageQuotasView struct {
	Filter string
	Rows   []usageQuotaRow
	Meters []meter.Meter
	Manage bool
	Form   usageQuotaForm
	Error  string
}

func (h *UsageConsole) quotasPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanViewUsage(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	filter := strings.TrimSpace(r.URL.Query().Get("client"))
	h.render(w, r, http.StatusOK, h.view(ctx, ac, filter, usageQuotaForm{Client: filter}))
}

func (h *UsageConsole) view(ctx context.Context, ac *auth.AuthContext, filter string, form usageQuotaForm) usageQuotasView {
	v := usageQuotasView{Filter: filter, Manage: auth.CanManageUsageQuotas(ac) == nil, Form: form}
	var clientID *string
	if filter != "" {
		cl, err := usageops.FindClient(ctx, h.Quotas.Clients, filter)
		if err != nil {
			v.Error = "No client " + filter + "."
			return v
		}
		id := string(cl.ID)
		clientID = &id
	}
	rows, err := h.Quotas.Quotas.List(ctx, clientID, nil)
	if err != nil {
		slog.ErrorContext(ctx, "ui: usage quotas not readable", "err", err)
		v.Error = "The quotas could not be read."
		return v
	}
	for _, q := range rows {
		v.Rows = append(v.Rows, usageQuotaRow{
			ID: q.ID, Client: q.ClientName + " (" + q.ClientIdentifier + ")", ClientID: q.ClientID,
			Meter: q.MeterCode, MeterName: q.MeterName, Unit: q.MeterUnit,
			PerHour: usageLimit(q.PerHour), PerDay: usageLimit(q.PerDay), PerMonth: usageLimit(q.PerMonth),
		})
	}
	if v.Manage {
		ms, err := h.Quotas.Meters.List(ctx, nil)
		if err != nil {
			slog.ErrorContext(ctx, "ui: meters not readable", "err", err)
		}
		for _, m := range ms {
			if !m.Retired {
				v.Meters = append(v.Meters, m)
			}
		}
	}
	return v
}

func usageLimit(n *int64) string {
	if n == nil {
		return "-"
	}
	return pushNumber(int(*n))
}

func (h *UsageConsole) render(w http.ResponseWriter, r *http.Request, status int, v usageQuotasView) {
	h.Shell.RenderStatus(w, r, status, shell.Page{Title: "Usage quotas", Path: usageQuotasPath}, usageQuotasPage(v))
}

// parseQuotaLimit reads a limit field: blank is no limit; anything else a whole number.
func parseQuotaLimit(raw string) (*int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, false
	}
	return &n, true
}

func (h *UsageConsole) setQuota(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageUsageQuotas(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	form := usageQuotaForm{
		Client: strings.TrimSpace(r.PostFormValue("client")), Meter: strings.TrimSpace(r.PostFormValue("meter")),
		PerHour: r.PostFormValue("perHour"), PerDay: r.PostFormValue("perDay"), PerMonth: r.PostFormValue("perMonth"),
	}
	cmd := usageops.SetQuotaCommand{ClientID: form.Client, Meter: form.Meter}
	var ok [3]bool
	cmd.PerHour, ok[0] = parseQuotaLimit(form.PerHour)
	cmd.PerDay, ok[1] = parseQuotaLimit(form.PerDay)
	cmd.PerMonth, ok[2] = parseQuotaLimit(form.PerMonth)
	if !ok[0] || !ok[1] || !ok[2] {
		form.Err = "A limit is a whole number, or blank for none."
		h.render(w, r, http.StatusBadRequest, h.view(ctx, ac, "", form))
		return
	}
	if _, err := usecaseop.Run(ctx, h.UoW, usageops.SetQuota(h.Quotas), cmd, auth.NewExecutionContext(ctx)); err != nil {
		if ue := usecase.AsError(err); ue != nil && ue.Kind != usecase.KindInternal && ue.Kind != usecase.KindAuthorization {
			form.Err = ue.Message
			h.render(w, r, http.StatusBadRequest, h.view(ctx, ac, "", form))
			return
		}
		h.Shell.Fail(w, r, err)
		return
	}
	h.Shell.SetFlash(w, flashUsageQuotaSet)
	http.Redirect(w, r, usageQuotasPath, http.StatusSeeOther)
}

func (h *UsageConsole) removeQuota(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageUsageQuotas(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	cmd := usageops.RemoveQuotaCommand{ID: chi.URLParam(r, "id")}
	if _, err := usecaseop.Run(ctx, h.UoW, usageops.RemoveQuota(h.Quotas), cmd, auth.NewExecutionContext(ctx)); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.Shell.SetFlash(w, flashUsageQuotaRemoved)
	http.Redirect(w, r, usageQuotasPath, http.StatusSeeOther)
}
