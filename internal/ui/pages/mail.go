package pages

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
)

// The Mail pages (docs/mail-spec.md section 11): types, limits, pauses, senders and domains, the
// suppression list and the deliveries. Every read and write goes through the mail routes' own
// handlers (mailapi.State), so a page checks and records as the API does: anchor scope,
// platform:admin:mail:view to read, platform:admin:mail:manage and a person to write.

const mailPath = "/ui/mail"

// MailConsole is the Mail pages (/ui/mail/...).
type MailConsole struct {
	API   *mailapi.State
	Shell *shell.Shell
}

// Mount registers the pages' routes (POSTs behind parseForm).
func (h *MailConsole) Mount(r chi.Router) {
	r.Get("/mail", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, mailPath+"/deliveries", http.StatusFound)
	})
	for _, s := range []string{"types", "limits", "pauses", "senders", "suppressions", "deliveries"} {
		r.Get("/mail/"+s, h.page(s))
	}
	post := r.With(parseForm)
	post.Post("/mail/types/{id}/settings", h.act("types", h.typeSettings))
	post.Post("/mail/limits", h.act("limits", h.setLimit))
	post.Post("/mail/limits/{id}/remove", h.act("limits", func(r *http.Request) error { return h.API.RemoveLimit(r.Context(), chi.URLParam(r, "id")) }))
	post.Post("/mail/pauses", h.act("pauses", h.pause))
	post.Post("/mail/pauses/{id}/resume", h.act("pauses", func(r *http.Request) error { return h.API.Resume(r.Context(), chi.URLParam(r, "id")) }))
	post.Post("/mail/domains", h.act("senders", h.createDomain))
	post.Post("/mail/domains/{id}/check", h.act("senders", func(r *http.Request) error { return h.API.CheckDomain(r.Context(), chi.URLParam(r, "id")) }))
	post.Post("/mail/domains/{id}/remove", h.act("senders", func(r *http.Request) error { return h.API.RemoveDomain(r.Context(), chi.URLParam(r, "id")) }))
	post.Post("/mail/senders", h.act("senders", h.setSender))
	post.Post("/mail/senders/{id}/remove", h.act("senders", func(r *http.Request) error { return h.API.RemoveSender(r.Context(), chi.URLParam(r, "id")) }))
	post.Post("/mail/suppressions/{id}/remove", h.act("suppressions", func(r *http.Request) error {
		return h.API.RemoveSuppression(r.Context(), chi.URLParam(r, "id"))
	}))
}

// mailView is what a Mail page shows.
type mailView struct {
	Section      string
	Title        string
	Manage       bool
	Error        string
	Query        map[string]string
	Types        []mailapi.MailTypeResponse
	Limits       []mailapi.MailLimitResponse
	Pauses       []mailapi.MailPauseResponse
	Domains      []mailapi.MailDomainResponse
	Senders      []mailapi.MailSenderResponse
	Suppressions []mailapi.MailSuppressionResponse
	Deliveries   []mailapi.MailDeliveryResponse
}

var mailTitles = map[string]string{
	"types": "Mail types", "limits": "Mail limits", "pauses": "Mail pauses", "senders": "Mail senders",
	"suppressions": "Mail suppressions", "deliveries": "Mail deliveries",
}

func (h *MailConsole) page(section string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		ac := auth.FromContext(ctx)
		if err := auth.CanViewMail(ac); err != nil {
			h.Shell.Fail(w, r, err)
			return
		}
		q := map[string]string{}
		for k := range r.URL.Query() {
			q[k] = strings.TrimSpace(r.URL.Query().Get(k))
		}
		v := mailView{Section: section, Title: mailTitles[section], Manage: auth.CanManageMail(ac) == nil, Query: q}
		var err error
		switch section {
		case "types":
			v.Types, err = h.API.Types(ctx, q["application"])
		case "limits":
			v.Limits, err = h.API.Limits(ctx, q["application"], q["client"])
		case "pauses":
			v.Pauses, err = h.API.Pauses(ctx)
		case "senders":
			if v.Domains, err = h.API.Domains(ctx); err == nil {
				v.Senders, err = h.API.Senders(ctx)
			}
		case "suppressions":
			v.Suppressions, err = h.API.Suppressions(ctx, q["client"], q["address"])
		case "deliveries":
			v.Deliveries, err = h.API.Deliveries(ctx, mailapi.DeliverySearch{
				ApplicationCode: q["application"], ClientID: q["client"], TypeCode: q["type"], Recipient: q["recipient"],
				Status: q["status"], Reference: q["reference"], MessageID: q["message"],
			})
		}
		if err != nil {
			v.Error = shellMessage(r, err)
		}
		h.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: v.Title, Path: mailPath + "/" + section}, mailPage(v))
	}
}

// shellMessage is the message the shell would show for err.
func shellMessage(r *http.Request, err error) string {
	_, msg := shell.Classify(r, err)
	return msg
}

// act runs a write and returns to the section with a flash, or shows the failure.
func (h *MailConsole) act(section string, do func(r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := auth.CanManageMail(auth.FromContext(r.Context())); err != nil {
			h.Shell.Fail(w, r, err)
			return
		}
		if err := do(r); err != nil {
			h.Shell.Fail(w, r, err)
			return
		}
		h.Shell.SetFlash(w, flashMailSaved)
		http.Redirect(w, r, mailPath+"/"+section, http.StatusSeeOther)
	}
}

func mailFormInt(r *http.Request, name string) *int64 {
	raw := strings.TrimSpace(r.PostFormValue(name))
	if raw == "" {
		return nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		n = -1 // refused by the operation's validation
	}
	return &n
}

func (h *MailConsole) typeSettings(r *http.Request) error {
	return h.API.SetTypeSettings(r.Context(), chi.URLParam(r, "id"), mailapi.MailTypeSettingsRequest{
		Essential: r.PostFormValue("essential") == "yes", RepeatWindowSeconds: mailFormInt(r, "repeatWindowSeconds"),
	})
}

func (h *MailConsole) setLimit(r *http.Request) error {
	return h.API.SetLimit(r.Context(), mailapi.SetMailLimitRequest{
		Level: r.PostFormValue("level"), ClientID: strings.TrimSpace(r.PostFormValue("client")),
		ApplicationCode: strings.TrimSpace(r.PostFormValue("application")), Subdomain: strings.TrimSpace(r.PostFormValue("subdomain")),
		TypeCode: strings.TrimSpace(r.PostFormValue("type")), PerHour: mailFormInt(r, "perHour"), PerDay: mailFormInt(r, "perDay"),
		PerMonth: mailFormInt(r, "perMonth"), Action: r.PostFormValue("action"),
	})
}

func (h *MailConsole) pause(r *http.Request) error {
	return h.API.Pause(r.Context(), mailapi.PauseMailRequest{
		ApplicationCode: strings.TrimSpace(r.PostFormValue("application")), TypeCode: strings.TrimSpace(r.PostFormValue("type")),
		ClientID: strings.TrimSpace(r.PostFormValue("client")),
	})
}

func (h *MailConsole) createDomain(r *http.Request) error {
	return h.API.CreateDomain(r.Context(), mailapi.CreateMailDomainRequest{
		Domain: strings.TrimSpace(r.PostFormValue("domain")), ClientID: strings.TrimSpace(r.PostFormValue("client")),
	})
}

func (h *MailConsole) setSender(r *http.Request) error {
	req := mailapi.SetMailSenderRequest{
		ApplicationCode: strings.TrimSpace(r.PostFormValue("application")), ClientID: strings.TrimSpace(r.PostFormValue("client")),
		Code: strings.TrimSpace(r.PostFormValue("code")), LocalPart: strings.TrimSpace(r.PostFormValue("localPart")),
		DomainID: strings.TrimSpace(r.PostFormValue("domain")),
	}
	if n := strings.TrimSpace(r.PostFormValue("displayName")); n != "" {
		req.DisplayName = &n
	}
	return h.API.SetSender(r.Context(), req)
}

func mailOr(p *string, def string) string {
	if p == nil || *p == "" {
		return def
	}
	return *p
}

func mailNum(p *int64) string {
	if p == nil {
		return "-"
	}
	return pushNumber(int(*p))
}

func mailWindow(t mailapi.MailTypeResponse) string {
	w := int64(t.DeclaredRepeatWindowSeconds)
	if t.RepeatWindowSeconds != nil {
		w = int64(*t.RepeatWindowSeconds)
	}
	if w == 0 {
		return "off"
	}
	return strconv.FormatInt(w, 10) + " s"
}

func mailWindowValue(t mailapi.MailTypeResponse) string {
	if t.RepeatWindowSeconds == nil {
		return ""
	}
	return strconv.Itoa(int(*t.RepeatWindowSeconds))
}
