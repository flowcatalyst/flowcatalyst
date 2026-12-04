package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	mailops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	mailtypeops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// The operator's routes (docs/mail-spec.md sections 2.3, 5, 7 and 11): anchor scope,
// platform:admin:mail:view to read, platform:admin:mail:manage (a person) to write.
func registerOperator(g apiroute.Group, s *State) {
	apiroute.Get(g, "listMailTypes", "/api/mail/types", "List mail types with their settings", s.listTypes)
	apiroute.Put(g, "setMailTypeSettings", "/api/mail/types/{id}/settings", "Set a mail type's essential mark and repeat window", http.StatusOK, s.setTypeSettings)
	apiroute.Get(g, "listMailLimits", "/api/mail/limits", "List mail limits", s.listLimits)
	apiroute.Put(g, "setMailLimit", "/api/mail/limits", "Set a mail limit (per client; a level and its keys)", http.StatusOK, s.setLimit)
	apiroute.Delete(g, "removeMailLimit", "/api/mail/limits/{id}", "Remove a mail limit", http.StatusNoContent, s.removeLimit)
	apiroute.Get(g, "listMailPauses", "/api/mail/pauses", "List mail pauses (operators' and surges')", s.listPauses)
	apiroute.Post(g, "pauseMail", "/api/mail/pauses", "Pause an application's mail, or a type's, for every client or one", http.StatusCreated, s.pause)
	apiroute.Delete(g, "resumeMail", "/api/mail/pauses/{id}", "Remove a pause; the deliveries it held are due at once", http.StatusNoContent, s.resume)
	apiroute.Get(g, "listMailSuppressions", "/api/mail/suppressions", "Search the suppression list", s.listSuppressions)
	apiroute.Delete(g, "removeMailSuppression", "/api/mail/suppressions/{id}", "Remove an address from the suppression list", http.StatusNoContent, s.removeSuppression)
	apiroute.Get(g, "listMailDomains", "/api/mail/domains", "List sending domains with the DNS records to publish", s.listDomains)
	apiroute.Post(g, "createMailDomain", "/api/mail/domains", "Add a sending domain and register it with the providers", http.StatusCreated, s.createDomain)
	apiroute.Post(g, "checkMailDomain", "/api/mail/domains/{id}/check", "Check a domain's ownership record and its providers' status", http.StatusOK, s.checkDomain)
	apiroute.Delete(g, "removeMailDomain", "/api/mail/domains/{id}", "Remove a domain no sender names", http.StatusNoContent, s.removeDomain)
	apiroute.Get(g, "listMailSenders", "/api/mail/senders", "List senders", s.listSenders)
	apiroute.Put(g, "setMailSender", "/api/mail/senders", "Set an application's sender of a code", http.StatusOK, s.setSender)
	apiroute.Delete(g, "removeMailSender", "/api/mail/senders/{id}", "Remove a sender", http.StatusNoContent, s.removeSender)
	apiroute.Get(g, "getMailSettings", "/api/applications/{appCode}/mail/settings", "Get an application's mail settings", s.getSettings)
	apiroute.Put(g, "setMailSettings", "/api/applications/{appCode}/mail/settings", "Set an application's mail settings", http.StatusOK, s.setSettings)
	apiroute.Get(g, "searchMailDeliveries", "/api/mail/deliveries", "Search mail deliveries", s.searchDeliveries)
}

// ── lookups ─────────────────────────────────────────────────────────────

func (s *State) appByCode(ctx context.Context, code string) (*application.Application, error) {
	a, err := s.Apps.FindByCode(ctx, strings.TrimSpace(code))
	if err != nil {
		return nil, usecase.Internal("REPO", "application lookup failed", err)
	}
	if a == nil {
		return nil, usecase.NotFound("APPLICATION_NOT_FOUND", "no application "+code)
	}
	return a, nil
}

// clientByCode resolves a client by its identifier or id; "" is none.
func (s *State) clientByCode(ctx context.Context, code string) (*client.Client, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, nil
	}
	cl, err := s.Clients.FindByIdentifier(ctx, code)
	if err == nil && cl == nil && strings.HasPrefix(code, "clt_") {
		cl, err = s.Clients.FindByID(ctx, code)
	}
	if err != nil {
		return nil, usecase.Internal("REPO", "client lookup failed", err)
	}
	if cl == nil {
		return nil, usecase.NotFound("CLIENT_NOT_FOUND", "no client "+code)
	}
	return cl, nil
}

func clientIDOf(cl *client.Client) *string {
	if cl == nil {
		return nil
	}
	id := string(cl.ID)
	return &id
}

func (s *State) typeByCode(ctx context.Context, code string) (*mailtype.Type, error) {
	t, err := s.MailTypes.FindByCode(ctx, strings.TrimSpace(code))
	if err != nil {
		return nil, usecase.Internal("REPO", "mail type lookup failed", err)
	}
	if t == nil {
		return nil, usecase.NotFound("MAIL_TYPE_NOT_FOUND", "no mail type "+code)
	}
	return t, nil
}

//go:fix inline

// ── types ───────────────────────────────────────────────────────────────

// MailTypeResponse is a type with its settings.
type MailTypeResponse struct {
	ID                          string  `json:"id"`
	Code                        string  `json:"code"`
	ApplicationCode             string  `json:"applicationCode"`
	Name                        string  `json:"name"`
	Description                 *string `json:"description,omitempty"`
	DeclaredRepeatWindowSeconds int32   `json:"declaredRepeatWindowSeconds"`
	RepeatWindowSeconds         *int32  `json:"repeatWindowSeconds" doc:"The operator's window; null: the declared one is in force"`
	Essential                   bool    `json:"essential"`
	MeterID                     string  `json:"meterId"`
}

// MailTypesResponse lists types.
type MailTypesResponse struct {
	Types []MailTypeResponse `json:"types"`
}

type listTypesInput struct {
	ApplicationCode string `query:"applicationCode" doc:"Only this application's types"`
}

func (s *State) listTypes(ctx context.Context, in *listTypesInput) (*apicommon.Out[MailTypesResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	var app *string
	if c := strings.TrimSpace(in.ApplicationCode); c != "" {
		app = &c
	}
	ts, err := s.MailTypes.List(ctx, app)
	if err != nil {
		return nil, usecase.Internal("REPO", "mail type list failed", err)
	}
	out := MailTypesResponse{Types: []MailTypeResponse{}}
	for _, t := range ts {
		out.Types = append(out.Types, MailTypeResponse{
			ID: t.ID, Code: t.Code, ApplicationCode: t.ApplicationCode, Name: t.Name, Description: t.Description,
			DeclaredRepeatWindowSeconds: t.DeclaredRepeatWindowSeconds, RepeatWindowSeconds: t.RepeatWindowSeconds,
			Essential: t.Essential, MeterID: t.MeterID,
		})
	}
	return &apicommon.Out[MailTypesResponse]{Body: out}, nil
}

// MailTypeSettingsRequest is an operator's settings of a type.
type MailTypeSettingsRequest struct {
	Essential           bool   `json:"essential" doc:"Skips the per-recipient cap and the limits (and nothing else)"`
	RepeatWindowSeconds *int64 `json:"repeatWindowSeconds" doc:"0 to 86400; null returns to the declared window; 0 turns repeat protection off"`
}

type typeSettingsInput struct {
	ID   string `path:"id"`
	Body MailTypeSettingsRequest
}

func (s *State) setTypeSettings(ctx context.Context, in *typeSettingsInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailtypeops.UpdateMailTypeSettings(s.MailTypes), mailtypeops.UpdateMailTypeSettingsCommand{
		TypeID: in.ID, Essential: in.Body.Essential, RepeatWindowSeconds: in.Body.RepeatWindowSeconds,
	}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── limits ──────────────────────────────────────────────────────────────

// MailLimitResponse is a limit.
type MailLimitResponse struct {
	ID            string    `json:"id"`
	Level         string    `json:"level"`
	ClientID      *string   `json:"clientId,omitempty" doc:"Absent: every client, each counted on its own"`
	ApplicationID *string   `json:"applicationId,omitempty"`
	Subdomain     *string   `json:"subdomain,omitempty"`
	TypeID        *string   `json:"typeId,omitempty"`
	PerHour       *int64    `json:"perHour"`
	PerDay        *int64    `json:"perDay"`
	PerMonth      *int64    `json:"perMonth"`
	Action        string    `json:"action"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// MailLimitsResponse lists limits.
type MailLimitsResponse struct {
	Limits []MailLimitResponse `json:"limits"`
}

type listLimitsInput struct {
	ApplicationCode string `query:"applicationCode"`
	ClientID        string `query:"clientId" doc:"The client's id or identifier"`
}

func (s *State) listLimits(ctx context.Context, in *listLimitsInput) (*apicommon.Out[MailLimitsResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	p := dbq.MailLimitListParams{}
	if in.ApplicationCode != "" {
		a, err := s.appByCode(ctx, in.ApplicationCode)
		if err != nil {
			return nil, err
		}
		p.ApplicationID = new(string(a.ID))
	}
	cl, err := s.clientByCode(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}
	p.ClientID = clientIDOf(cl)
	rows, err := s.Repo.Queries().MailLimitList(ctx, p)
	if err != nil {
		return nil, usecase.Internal("REPO", "limit list failed", err)
	}
	out := MailLimitsResponse{Limits: []MailLimitResponse{}}
	for _, r := range rows {
		out.Limits = append(out.Limits, MailLimitResponse{
			ID: r.ID, Level: r.Level, ClientID: r.ClientID, ApplicationID: r.ApplicationID, Subdomain: r.Subdomain,
			TypeID: r.TypeID, PerHour: r.PerHour, PerDay: r.PerDay, PerMonth: r.PerMonth, Action: r.Action, UpdatedAt: r.UpdatedAt,
		})
	}
	return &apicommon.Out[MailLimitsResponse]{Body: out}, nil
}

// SetMailLimitRequest sets a limit: the level and its keys.
type SetMailLimitRequest struct {
	Level           string   `json:"level" enum:"CLIENT,APPLICATION,SUBDOMAIN,TYPE"`
	ClientID        string   `json:"clientId,omitempty" doc:"The client's id or identifier; absent: every client, each counted on its own"`
	ApplicationCode string   `json:"applicationCode,omitempty" doc:"APPLICATION and SUBDOMAIN"`
	Subdomain       string   `json:"subdomain,omitempty" doc:"SUBDOMAIN"`
	TypeCode        string   `json:"typeCode,omitempty" doc:"TYPE"`
	PerHour         *int64   `json:"perHour,omitempty"`
	PerDay          *int64   `json:"perDay,omitempty"`
	PerMonth        *int64   `json:"perMonth,omitempty"`
	Action          string   `json:"action,omitempty" enum:"DROP,HOLD" doc:"DROP (the default) or HOLD until the window allows it"`
	_               struct{} `additionalProperties:"false"`
}

// IDResponse names what a write created or set.
type IDResponse struct {
	ID string `json:"id"`
}

func (s *State) setLimit(ctx context.Context, req *apicommon.In[SetMailLimitRequest]) (*apicommon.Out[IDResponse], error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	b := req.Body
	cmd := mailops.SetLimitCommand{Level: b.Level, PerHour: b.PerHour, PerDay: b.PerDay, PerMonth: b.PerMonth, Action: b.Action}
	if cmd.Action == "" {
		cmd.Action = "DROP"
	}
	cl, err := s.clientByCode(ctx, b.ClientID)
	if err != nil {
		return nil, err
	}
	cmd.ClientID = clientIDOf(cl)
	switch {
	case b.TypeCode != "":
		t, err := s.typeByCode(ctx, b.TypeCode)
		if err != nil {
			return nil, err
		}
		cmd.ApplicationID, cmd.TypeID, cmd.ApplicationCode, cmd.TypeCode = &t.ApplicationID, &t.ID, &t.ApplicationCode, &t.Code
	case b.ApplicationCode != "":
		a, err := s.appByCode(ctx, b.ApplicationCode)
		if err != nil {
			return nil, err
		}
		cmd.ApplicationID, cmd.ApplicationCode = new(string(a.ID)), &a.Code
	}
	if b.Subdomain != "" {
		cmd.Subdomain = &b.Subdomain
	}
	ev, err := usecaseop.Run(ctx, s.UoW, mailops.SetLimit(s.Repo), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[IDResponse]{Body: IDResponse{ID: ev.LimitID}}, nil
}

type idInput struct {
	ID string `path:"id"`
}

func (s *State) removeLimit(ctx context.Context, in *idInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.RemoveLimit(s.Repo), mailops.RemoveLimitCommand{LimitID: in.ID}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── pauses ──────────────────────────────────────────────────────────────

// MailPauseResponse is a pause.
type MailPauseResponse struct {
	ID            string    `json:"id"`
	ApplicationID string    `json:"applicationId"`
	ClientID      *string   `json:"clientId,omitempty"`
	TypeID        *string   `json:"typeId,omitempty"`
	Reason        string    `json:"reason" enum:"OPERATOR,SURGE"`
	CreatedAt     time.Time `json:"createdAt"`
}

// MailPausesResponse lists pauses.
type MailPausesResponse struct {
	Pauses []MailPauseResponse `json:"pauses"`
}

type listPausesInput struct {
	ApplicationCode string `query:"applicationCode"`
}

func (s *State) listPauses(ctx context.Context, in *listPausesInput) (*apicommon.Out[MailPausesResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	var appID *string
	if in.ApplicationCode != "" {
		a, err := s.appByCode(ctx, in.ApplicationCode)
		if err != nil {
			return nil, err
		}
		appID = new(string(a.ID))
	}
	rows, err := s.Repo.Queries().MailPauseList(ctx, appID)
	if err != nil {
		return nil, usecase.Internal("REPO", "pause list failed", err)
	}
	out := MailPausesResponse{Pauses: []MailPauseResponse{}}
	for _, r := range rows {
		out.Pauses = append(out.Pauses, MailPauseResponse{ID: r.ID, ApplicationID: r.ApplicationID, ClientID: r.ClientID, TypeID: r.TypeID, Reason: r.Reason, CreatedAt: r.CreatedAt})
	}
	return &apicommon.Out[MailPausesResponse]{Body: out}, nil
}

// PauseMailRequest pauses a scope: an application, or a type (typeCode), for every client or one.
type PauseMailRequest struct {
	ApplicationCode string   `json:"applicationCode,omitempty" doc:"The application (or give typeCode)"`
	TypeCode        string   `json:"typeCode,omitempty" doc:"Pause only this type (the application receives platform:mail:type:paused)"`
	ClientID        string   `json:"clientId,omitempty" doc:"Only this client (its id or identifier)"`
	_               struct{} `additionalProperties:"false"`
}

func (s *State) pause(ctx context.Context, req *apicommon.In[PauseMailRequest]) (*apicommon.Out[IDResponse], error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	b := req.Body
	cmd := mailops.PauseCommand{}
	if b.TypeCode != "" {
		t, err := s.typeByCode(ctx, b.TypeCode)
		if err != nil {
			return nil, err
		}
		cmd.ApplicationID, cmd.ApplicationCode, cmd.TypeID, cmd.TypeCode = t.ApplicationID, t.ApplicationCode, &t.ID, t.Code
	} else {
		a, err := s.appByCode(ctx, b.ApplicationCode)
		if err != nil {
			return nil, err
		}
		cmd.ApplicationID, cmd.ApplicationCode = string(a.ID), a.Code
	}
	cl, err := s.clientByCode(ctx, b.ClientID)
	if err != nil {
		return nil, err
	}
	cmd.ClientID = clientIDOf(cl)
	if cl != nil {
		cmd.ClientCode = cl.Identifier
	}
	ev, err := usecaseop.Run(ctx, s.UoW, mailops.Pause(s.Repo), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	var id string
	switch e := ev.(type) {
	case mail.TypePauseEvent:
		id = e.PauseID
	case mailops.ApplicationPause:
		id = e.PauseID
	}
	return &apicommon.Out[IDResponse]{Body: IDResponse{ID: id}}, nil
}

func (s *State) resume(ctx context.Context, in *idInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	p, err := s.Repo.FindPause(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "pause lookup failed", err)
	}
	cmd := mailops.ResumeCommand{PauseID: in.ID}
	if p != nil {
		if a, err := s.Apps.FindByID(ctx, p.ApplicationID); err == nil && a != nil {
			cmd.ApplicationCode = a.Code
		}
		if p.TypeID != nil {
			if t, err := s.MailTypes.FindByID(ctx, *p.TypeID); err == nil && t != nil {
				cmd.TypeCode = t.Code
			}
		}
		if p.ClientID != nil {
			if cl, err := s.Clients.FindByID(ctx, *p.ClientID); err == nil && cl != nil {
				cmd.ClientCode = cl.Identifier
			}
		}
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.Resume(s.Repo), cmd, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── suppressions ────────────────────────────────────────────────────────

// MailSuppressionResponse is an entry of the suppression list.
type MailSuppressionResponse struct {
	ID         string    `json:"id"`
	ClientID   string    `json:"clientId" doc:"Empty for mail with no client"`
	Address    string    `json:"address"`
	Reason     string    `json:"reason" enum:"BOUNCE,COMPLAINT"`
	Provider   *string   `json:"provider,omitempty"`
	DeliveryID *string   `json:"deliveryId,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

// MailSuppressionsResponse lists entries (at most 200, newest first).
type MailSuppressionsResponse struct {
	Suppressions []MailSuppressionResponse `json:"suppressions"`
}

type listSuppressionsInput struct {
	ClientID string `query:"clientId" doc:"The client's id or identifier"`
	Address  string `query:"address"`
}

func (s *State) listSuppressions(ctx context.Context, in *listSuppressionsInput) (*apicommon.Out[MailSuppressionsResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	p := dbq.MailSuppressionListParams{MaxRows: 200}
	cl, err := s.clientByCode(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}
	p.ClientKey = clientIDOf(cl)
	if a := strings.ToLower(strings.TrimSpace(in.Address)); a != "" {
		p.AddressLower = &a
	}
	rows, err := s.Repo.Queries().MailSuppressionList(ctx, p)
	if err != nil {
		return nil, usecase.Internal("REPO", "suppression list failed", err)
	}
	out := MailSuppressionsResponse{Suppressions: []MailSuppressionResponse{}}
	for _, r := range rows {
		out.Suppressions = append(out.Suppressions, MailSuppressionResponse{ID: r.ID, ClientID: r.ClientKey, Address: r.AddressLower, Reason: r.Reason, Provider: r.Provider, DeliveryID: r.DeliveryID, CreatedAt: r.CreatedAt})
	}
	return &apicommon.Out[MailSuppressionsResponse]{Body: out}, nil
}

func (s *State) removeSuppression(ctx context.Context, in *idInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.RemoveSuppression(s.Repo), mailops.RemoveSuppressionCommand{SuppressionID: in.ID}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── domains ─────────────────────────────────────────────────────────────

// MailDomainResponse is a sending domain.
type MailDomainResponse struct {
	ID             string                          `json:"id"`
	Domain         string                          `json:"domain"`
	ClientID       *string                         `json:"clientId,omitempty" doc:"Absent: a domain of the platform's own"`
	Status         string                          `json:"status" enum:"PENDING,VERIFIED"`
	OwnershipFound bool                            `json:"ownershipFound"`
	Records        []provider.DNSRecord            `json:"records" doc:"The DNS records to publish"`
	Providers      map[string]provider.DomainState `json:"providers" doc:"Each provider's status for the domain"`
	CheckedAt      *time.Time                      `json:"checkedAt,omitempty"`
	VerifiedAt     *time.Time                      `json:"verifiedAt,omitempty"`
}

// MailDomainsResponse lists domains.
type MailDomainsResponse struct {
	Domains []MailDomainResponse `json:"domains"`
}

func domainResponse(d dbq.MailDomain) MailDomainResponse {
	out := MailDomainResponse{
		ID: d.ID, Domain: d.Domain, ClientID: d.ClientID, Status: d.Status, OwnershipFound: d.OwnershipVerifiedAt != nil,
		Records: []provider.DNSRecord{}, Providers: map[string]provider.DomainState{}, CheckedAt: d.CheckedAt, VerifiedAt: d.VerifiedAt,
	}
	_ = json.Unmarshal(d.DnsRecords, &out.Records)
	_ = json.Unmarshal(d.ProviderStatus, &out.Providers)
	return out
}

type listDomainsInput struct {
	ClientID string `query:"clientId" doc:"The client's id or identifier"`
}

func (s *State) listDomains(ctx context.Context, in *listDomainsInput) (*apicommon.Out[MailDomainsResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	cl, err := s.clientByCode(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}
	rows, err := s.Repo.Queries().MailDomainList(ctx, clientIDOf(cl))
	if err != nil {
		return nil, usecase.Internal("REPO", "domain list failed", err)
	}
	out := MailDomainsResponse{Domains: []MailDomainResponse{}}
	for _, r := range rows {
		out.Domains = append(out.Domains, domainResponse(r))
	}
	return &apicommon.Out[MailDomainsResponse]{Body: out}, nil
}

// CreateMailDomainRequest adds a domain.
type CreateMailDomainRequest struct {
	Domain   string   `json:"domain"`
	ClientID string   `json:"clientId,omitempty" doc:"The client whose domain it is (id or identifier); absent: the platform's own"`
	_        struct{} `additionalProperties:"false"`
}

func (s *State) createDomain(ctx context.Context, req *apicommon.In[CreateMailDomainRequest]) (*apicommon.Out[MailDomainResponse], error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	cl, err := s.clientByCode(ctx, req.Body.ClientID)
	if err != nil {
		return nil, err
	}
	ev, err := usecaseop.Run(ctx, s.UoW, mailops.CreateDomain(s.Repo, s.Checker), mailops.CreateDomainCommand{Domain: req.Body.Domain, ClientID: clientIDOf(cl)}, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	return s.domainOut(ctx, ev.DomainID)
}

func (s *State) domainOut(ctx context.Context, id string) (*apicommon.Out[MailDomainResponse], error) {
	d, err := s.Repo.FindDomain(ctx, id)
	if err != nil || d == nil {
		return nil, usecase.Internal("REPO", "domain lookup failed", err)
	}
	return &apicommon.Out[MailDomainResponse]{Body: domainResponse(d.MailDomain)}, nil
}

func (s *State) checkDomain(ctx context.Context, in *idInput) (*apicommon.Out[MailDomainResponse], error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.CheckDomain(s.Repo, s.Checker), mailops.CheckDomainCommand{DomainID: in.ID}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return s.domainOut(ctx, in.ID)
}

func (s *State) removeDomain(ctx context.Context, in *idInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.RemoveDomain(s.Repo), mailops.RemoveDomainCommand{DomainID: in.ID}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── senders ─────────────────────────────────────────────────────────────

// MailSenderResponse is a sender.
type MailSenderResponse struct {
	ID            string  `json:"id"`
	ApplicationID string  `json:"applicationId"`
	ClientID      *string `json:"clientId,omitempty"`
	Code          string  `json:"code"`
	LocalPart     string  `json:"localPart"`
	DisplayName   *string `json:"displayName,omitempty"`
	DomainID      string  `json:"domainId"`
}

// MailSendersResponse lists senders.
type MailSendersResponse struct {
	Senders []MailSenderResponse `json:"senders"`
}

type listSendersInput struct {
	ApplicationCode string `query:"applicationCode"`
	ClientID        string `query:"clientId" doc:"The client's id or identifier"`
}

func (s *State) listSenders(ctx context.Context, in *listSendersInput) (*apicommon.Out[MailSendersResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	p := dbq.MailSenderListParams{}
	if in.ApplicationCode != "" {
		a, err := s.appByCode(ctx, in.ApplicationCode)
		if err != nil {
			return nil, err
		}
		p.ApplicationID = new(string(a.ID))
	}
	cl, err := s.clientByCode(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}
	p.ClientID = clientIDOf(cl)
	rows, err := s.Repo.Queries().MailSenderList(ctx, p)
	if err != nil {
		return nil, usecase.Internal("REPO", "sender list failed", err)
	}
	out := MailSendersResponse{Senders: []MailSenderResponse{}}
	for _, r := range rows {
		out.Senders = append(out.Senders, MailSenderResponse{ID: r.ID, ApplicationID: r.ApplicationID, ClientID: r.ClientID, Code: r.Code, LocalPart: r.LocalPart, DisplayName: r.DisplayName, DomainID: r.DomainID})
	}
	return &apicommon.Out[MailSendersResponse]{Body: out}, nil
}

// SetMailSenderRequest sets an application's sender of a code.
type SetMailSenderRequest struct {
	ApplicationCode string   `json:"applicationCode"`
	ClientID        string   `json:"clientId,omitempty" doc:"The client (id or identifier); absent: the platform sender, on a platform domain"`
	Code            string   `json:"code" doc:"[a-z][a-z0-9-]*; default is the default sender"`
	LocalPart       string   `json:"localPart"`
	DisplayName     *string  `json:"displayName,omitempty"`
	DomainID        string   `json:"domainId"`
	_               struct{} `additionalProperties:"false"`
}

func (s *State) setSender(ctx context.Context, req *apicommon.In[SetMailSenderRequest]) (*apicommon.Out[IDResponse], error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	b := req.Body
	a, err := s.appByCode(ctx, b.ApplicationCode)
	if err != nil {
		return nil, err
	}
	cl, err := s.clientByCode(ctx, b.ClientID)
	if err != nil {
		return nil, err
	}
	ev, err := usecaseop.Run(ctx, s.UoW, mailops.SetSender(s.Repo), mailops.SetSenderCommand{
		ApplicationID: string(a.ID), ApplicationCode: a.Code, ClientID: clientIDOf(cl), Code: b.Code,
		LocalPart: b.LocalPart, DisplayName: b.DisplayName, DomainID: b.DomainID,
	}, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[IDResponse]{Body: IDResponse{ID: ev.SenderID}}, nil
}

func (s *State) removeSender(ctx context.Context, in *idInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	cmd := mailops.RemoveSenderCommand{SenderID: in.ID}
	if sr, err := s.Repo.FindSender(ctx, in.ID); err == nil && sr != nil {
		if a, err := s.Apps.FindByID(ctx, sr.ApplicationID); err == nil && a != nil {
			cmd.ApplicationCode = a.Code
		}
	}
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.RemoveSender(s.Repo), cmd, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── settings ────────────────────────────────────────────────────────────

// MailSettings is an application's mail settings; null is the default.
type MailSettings struct {
	IngestPaused     bool     `json:"ingestPaused" doc:"Answer 429 to the application's MAIL batches (its outbox keeps the rows)"`
	IngestRate       *int32   `json:"ingestRate" doc:"Messages a second, per process (default 50)"`
	IngestBurst      *int32   `json:"ingestBurst" doc:"Default 500"`
	RecipientPerHour *int32   `json:"recipientPerHour" doc:"Deliveries to one address an hour (default 20)"`
	RecipientPerDay  *int32   `json:"recipientPerDay" doc:"Deliveries to one address a day (default 100)"`
	_                struct{} `additionalProperties:"false"`
}

type appCodeInput struct {
	AppCode string `path:"appCode"`
}

func (s *State) getSettings(ctx context.Context, in *appCodeInput) (*apicommon.Out[MailSettings], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	a, err := s.appByCode(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	st, err := s.Repo.FindSettings(ctx, string(a.ID))
	if err != nil {
		return nil, usecase.Internal("REPO", "settings lookup failed", err)
	}
	return &apicommon.Out[MailSettings]{Body: MailSettings{
		IngestPaused: st.IngestPaused, IngestRate: st.IngestRate, IngestBurst: st.IngestBurst,
		RecipientPerHour: st.RecipientPerHour, RecipientPerDay: st.RecipientPerDay,
	}}, nil
}

type setSettingsInput struct {
	AppCode string `path:"appCode"`
	Body    MailSettings
}

func (s *State) setSettings(ctx context.Context, in *setSettingsInput) (*apicommon.Empty, error) {
	if err := auth.CanManageMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	a, err := s.appByCode(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	b := in.Body
	if _, err := usecaseop.Run(ctx, s.UoW, mailops.UpdateSettings(s.Repo), mailops.UpdateSettingsCommand{
		ApplicationID: string(a.ID), ApplicationCode: a.Code, IngestPaused: b.IngestPaused, IngestRate: b.IngestRate,
		IngestBurst: b.IngestBurst, RecipientPerHour: b.RecipientPerHour, RecipientPerDay: b.RecipientPerDay,
	}, auth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── deliveries ──────────────────────────────────────────────────────────

// MailDeliveryResponse is a delivery and its message's headline.
type MailDeliveryResponse struct {
	ID          string     `json:"id"`
	MessageID   string     `json:"messageId"`
	CreatedAt   time.Time  `json:"createdAt"`
	ClientID    *string    `json:"clientId,omitempty"`
	Type        string     `json:"type"`
	Reference   *string    `json:"reference,omitempty"`
	Subject     string     `json:"subject"`
	Recipient   string     `json:"recipient"`
	Role        string     `json:"role"`
	Status      string     `json:"status"`
	Reason      *string    `json:"reason,omitempty"`
	Attempts    int32      `json:"attempts"`
	Provider    *string    `json:"provider,omitempty"`
	LastError   *string    `json:"lastError,omitempty"`
	SentAt      *time.Time `json:"sentAt,omitempty"`
	DeliveredAt *time.Time `json:"deliveredAt,omitempty"`
	BouncedAt   *time.Time `json:"bouncedAt,omitempty"`
	DroppedAt   *time.Time `json:"droppedAt,omitempty"`
}

// MailDeliveriesResponse lists deliveries, newest first, at most 200.
type MailDeliveriesResponse struct {
	Deliveries []MailDeliveryResponse `json:"deliveries"`
}

type searchDeliveriesInput struct {
	ApplicationCode string `query:"applicationCode"`
	ClientID        string `query:"clientId" doc:"The client's id or identifier"`
	TypeCode        string `query:"typeCode"`
	Recipient       string `query:"recipient"`
	Status          string `query:"status" enum:",PENDING,HELD,SENDING,SENT,DELIVERED,BOUNCED,COMPLAINED,DROPPED"`
	Reference       string `query:"reference"`
	MessageID       string `query:"messageId"`
}

// SearchDeliveries is the operator's search (the console uses it).
func (s *State) SearchDeliveries(ctx context.Context, in *searchDeliveriesInput) ([]MailDeliveryResponse, error) {
	p := dbq.MailDeliverySearchParams{MaxRows: 200}
	if in.ApplicationCode != "" {
		a, err := s.appByCode(ctx, in.ApplicationCode)
		if err != nil {
			return nil, err
		}
		p.ApplicationID = new(string(a.ID))
	}
	cl, err := s.clientByCode(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}
	p.ClientID = clientIDOf(cl)
	if in.TypeCode != "" {
		t, err := s.typeByCode(ctx, in.TypeCode)
		if err != nil {
			return nil, err
		}
		p.TypeID = &t.ID
	}
	set := func(dst **string, v string) {
		if v = strings.TrimSpace(v); v != "" {
			*dst = &v
		}
	}
	set(&p.RecipientLower, strings.ToLower(in.Recipient))
	set(&p.Status, in.Status)
	set(&p.Reference, in.Reference)
	set(&p.MessageID, in.MessageID)
	rows, err := s.Repo.Queries().MailDeliverySearch(ctx, p)
	if err != nil {
		return nil, usecase.Internal("REPO", "delivery search failed", err)
	}
	out := []MailDeliveryResponse{}
	for _, r := range rows {
		out = append(out, MailDeliveryResponse{
			ID: r.ID, MessageID: r.MessageID, CreatedAt: r.CreatedAt, ClientID: r.ClientID, Type: r.TypeCode,
			Reference: r.Reference, Subject: r.Subject, Recipient: r.Recipient, Role: r.Role, Status: r.Status,
			Reason: r.Reason, Attempts: r.Attempts, Provider: r.Provider, LastError: r.LastError, SentAt: r.SentAt,
			DeliveredAt: r.DeliveredAt, BouncedAt: r.BouncedAt, DroppedAt: r.DroppedAt,
		})
	}
	return out, nil
}

func (s *State) searchDeliveries(ctx context.Context, in *searchDeliveriesInput) (*apicommon.Out[MailDeliveriesResponse], error) {
	if err := auth.CanViewMail(auth.FromContext(ctx)); err != nil {
		return nil, err
	}
	out, err := s.SearchDeliveries(ctx, in)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[MailDeliveriesResponse]{Body: MailDeliveriesResponse{Deliveries: out}}, nil
}
