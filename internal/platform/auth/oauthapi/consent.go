package oauthapi

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientmetadata"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
)

// The consent of a person to a client identified by a metadata document
// (docs/mcp-auth-spec.md section 4.6). Such a client is anyone who can serve
// a JSON file, so the platform never issues it a code on its own say: after
// sign-in, /oauth/authorize stores a pending consent and sends the browser
// here; the page shows who is asking, where the browser goes next, for which
// application and with exactly which permissions; Allow issues the code with
// those permissions as its scope. Nothing is remembered: every authorization
// asks again.

// ConsentStore holds pending consents. Satisfied by
// *grantstore.ConsentRepository.
type ConsentStore interface {
	Insert(ctx context.Context, c *grantstore.PendingConsent) error
	Find(ctx context.Context, id, principalID string) (*grantstore.PendingConsent, error)
	Consume(ctx context.Context, id, principalID string) (*grantstore.PendingConsent, error)
}

// consentRequest is the authorization request that needs a consent.
type consentRequest struct {
	client              *auth.OAuthClient
	subject             string
	authTime            time.Time
	resource            *oauthresource.Resource
	scope               string
	redirectURI         string
	state               string
	nonce               string
	codeChallenge       string
	codeChallengeMethod string
}

// startConsent stores the pending consent and sends the browser to the page,
// or redirects with access_denied when the person holds no permission of the
// resource's application within what was asked.
func (s *State) startConsent(w http.ResponseWriter, r *http.Request, req consentRequest) {
	if s.Consents == nil || s.Principals == nil {
		s.errorRedirect(w, r, req.redirectURI, "server_error", "Internal error", req.state)
		return
	}
	p, err := s.Principals.FindByID(r.Context(), ids.PrincipalID(req.subject))
	if err != nil || p == nil {
		s.errorRedirect(w, r, req.redirectURI, "server_error", "Internal error", req.state)
		return
	}
	_, granted, err := s.resourceGrant(r.Context(), p, req.resource, req.scope)
	switch {
	case errors.Is(err, errEmptyGrant):
		s.errorRedirect(w, r, req.redirectURI, "access_denied", "You hold no permission of the application this resource belongs to", req.state)
		return
	case err != nil:
		s.errorRedirect(w, r, req.redirectURI, "server_error", "Internal error", req.state)
		return
	}
	var flow []string
	for f := range strings.FieldsSeq(req.scope) {
		if _, reserved := oidcReservedScopes[f]; reserved && !slices.Contains(flow, f) {
			flow = append(flow, f)
		}
	}
	pc := &grantstore.PendingConsent{
		ID:                  randomString(32),
		PrincipalID:         req.subject,
		ClientID:            req.client.ClientID,
		ClientName:          req.client.ClientName,
		RedirectURI:         req.redirectURI,
		FlowScopes:          flow,
		Permissions:         granted,
		Resource:            req.resource.URI,
		ResourceName:        req.resource.Name,
		ApplicationCode:     req.resource.ApplicationCode,
		State:               req.state,
		Nonce:               strPtrOrNil(req.nonce),
		CodeChallenge:       strPtrOrNil(req.codeChallenge),
		CodeChallengeMethod: strPtrOrNil(req.codeChallengeMethod),
		AuthTime:            req.authTime,
	}
	if err := s.Consents.Insert(r.Context(), pc); err != nil {
		s.errorRedirect(w, r, req.redirectURI, "server_error", "Internal error", req.state)
		return
	}
	http.Redirect(w, r, "/oauth/consent?id="+url.QueryEscape(pc.ID), http.StatusSeeOther)
}

// ConsentPage is GET /oauth/consent?id=: the page of a pending consent, for
// the principal it was made for.
func (s *State) ConsentPage(w http.ResponseWriter, r *http.Request) {
	pc, subject := s.loadConsent(w, r, r.URL.Query().Get("id"), false)
	if pc == nil {
		return
	}
	view := consentView{
		ClientHost:   hostOf(pc.ClientID),
		ClientID:     pc.ClientID,
		ClientName:   pc.ClientName,
		RedirectHost: hostOf(pc.RedirectURI),
		Loopback:     isLoopbackURI(pc.RedirectURI),
		Resource:     pc.Resource,
		ResourceName: pc.ResourceName,
		Application:  pc.ApplicationCode,
		Permissions:  pc.Permissions,
		Account:      s.accountLabel(r.Context(), subject),
		ID:           pc.ID,
		Minutes:      max(1, int(time.Until(pc.ExpiresAt).Round(time.Minute)/time.Minute)),
	}
	setConsentHeaders(w.Header(), pc.RedirectURI)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = consentTemplate.Execute(w, view)
}

// ConsentAnswer is POST /oauth/consent: the person's Allow or Deny. Only a
// same-origin post counts, and the pending consent is used once.
func (s *State) ConsentAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		writeConsentMessage(w, http.StatusForbidden, "This answer did not come from the approval page.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		writeConsentMessage(w, http.StatusBadRequest, "This answer could not be read.")
		return
	}
	pc, subject := s.loadConsent(w, r, r.PostForm.Get("id"), true)
	if pc == nil {
		return
	}
	if r.PostForm.Get("decision") != "allow" {
		s.consentRedirect(w, r, pc.RedirectURI, "error=access_denied&error_description="+pctEncode("The person did not allow access"), pc.State)
		return
	}
	scope := strings.Join(append(slices.Clone(pc.FlowScopes), pc.Permissions...), " ")
	code := grantstore.NewAuthorizationCode(randomString(64), ids.OAuthClientID(pc.ClientID), subject, pc.RedirectURI)
	code.Scope = &scope
	code.Nonce = pc.Nonce
	code.State = strPtrOrNil(pc.State)
	code.AuthTime = pc.AuthTime
	resource := pc.Resource
	code.Resource = &resource
	if pc.CodeChallenge != nil {
		method := "S256"
		if pc.CodeChallengeMethod != nil && *pc.CodeChallengeMethod != "" {
			method = *pc.CodeChallengeMethod
		}
		code.CodeChallenge = pc.CodeChallenge
		code.CodeChallengeMethod = &method
	}
	if err := s.AuthCodes.Insert(r.Context(), code); err != nil {
		s.consentRedirect(w, r, pc.RedirectURI, "error=server_error&error_description="+pctEncode("Failed to create authorization code"), pc.State)
		return
	}
	s.consentRedirect(w, r, pc.RedirectURI, "code="+pctEncode(code.Code), pc.State)
}

// loadConsent finds (or, consume, uses up) the pending consent id for the
// signed-in principal, or writes the page that says it is gone.
func (s *State) loadConsent(w http.ResponseWriter, r *http.Request, id string, consume bool) (*grantstore.PendingConsent, string) {
	if s.Consents == nil {
		writeConsentMessage(w, http.StatusNotFound, "There is nothing to approve here.")
		return nil, ""
	}
	tok, oldName := s.sessionToken(r)
	subject, ok := "", false
	if tok != "" && s.ValidateSession != nil {
		subject, _, ok = s.ValidateSession(r.Context(), tok, oldName)
	}
	if !ok {
		writeConsentMessage(w, http.StatusUnauthorized, "You are no longer signed in. Start again from the application.")
		return nil, ""
	}
	if id == "" || len(id) > 128 {
		writeConsentMessage(w, http.StatusBadRequest, "This approval request has expired or was made for another sign-in. Start again from the application.")
		return nil, ""
	}
	var pc *grantstore.PendingConsent
	var err error
	if consume {
		pc, err = s.Consents.Consume(r.Context(), id, subject)
	} else {
		pc, err = s.Consents.Find(r.Context(), id, subject)
	}
	switch {
	case err != nil:
		writeConsentMessage(w, http.StatusInternalServerError, "Something went wrong. Start again from the application.")
		return nil, ""
	case pc == nil:
		writeConsentMessage(w, http.StatusBadRequest, "This approval request has expired or was made for another sign-in. Start again from the application.")
		return nil, ""
	}
	return pc, subject
}

// consentRedirect answers the POST with 303 (the browser then GETs the
// client's redirect_uri; a 307 would post the form to it) carrying params,
// the state and the issuer.
func (s *State) consentRedirect(w http.ResponseWriter, r *http.Request, redirectURI, params, state string) {
	u := redirectURI + querySep(redirectURI) + params
	if state != "" {
		u += "&state=" + pctEncode(state)
	}
	u += s.issParam()
	http.Redirect(w, r, u, http.StatusSeeOther) //nolint:gosec // G710: the redirect_uri was matched against the client's document before the consent was stored
}

// sameOrigin reports whether the post's Origin is the platform's own.
func (s *State) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || s.BaseURL == "" {
		return false
	}
	want, err := oauthresource.Canonical(s.BaseURL)
	if err != nil {
		return false
	}
	got, err := oauthresource.Canonical(origin)
	return err == nil && oauthresource.Origin(got) == oauthresource.Origin(want)
}

// accountLabel is how the page names the signed-in account.
func (s *State) accountLabel(ctx context.Context, subject string) string {
	if s.Principals == nil {
		return ""
	}
	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(subject))
	if err != nil || p == nil {
		return ""
	}
	if p.UserIdentity != nil && p.UserIdentity.Email != "" {
		return p.UserIdentity.Email
	}
	return p.Name
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Host
}

func isLoopbackURI(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && clientmetadata.IsLoopbackHost(u.Hostname())
}

// setConsentHeaders: never framed, no referrer, not cached, and the form may
// post only to the platform and be followed only to the client's redirect.
func setConsentHeaders(h http.Header, redirectURI string) {
	formAction := "'self'"
	if u, err := url.Parse(redirectURI); err == nil && u.Scheme != "" && u.Host != "" {
		formAction += " " + u.Scheme + "://" + u.Host
	}
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; form-action "+formAction)
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
}

func writeConsentMessage(w http.ResponseWriter, status int, message string) {
	setConsentHeaders(w.Header(), "")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = consentMessageTemplate.Execute(w, message)
}

type consentView struct {
	ClientHost, ClientID, ClientName string
	RedirectHost                     string
	Loopback                         bool
	Resource, ResourceName           string
	Application                      string
	Permissions                      []string
	Account                          string
	ID                               string
	Minutes                          int
}

const consentStyle = `body{font-family:system-ui,sans-serif;max-width:36rem;margin:2rem auto;padding:0 1rem;color:#1a1a1a;line-height:1.45}
h1{font-size:1.25rem;font-weight:600;margin-bottom:.25rem}.host{font-size:1.75rem;font-weight:700;word-break:break-all;margin:.5rem 0}
.claim{color:#555}.warn{background:#fff4e5;border:1px solid #f0b46c;padding:.75rem;border-radius:.375rem}
ul{padding-left:1.25rem}code{font-size:.9em;word-break:break-all}.actions{display:flex;gap:.75rem;margin-top:1.5rem}
button{font-size:1rem;padding:.6rem 1.2rem;border-radius:.375rem;border:1px solid #888;background:#fff;cursor:pointer}
button.allow{background:#1d4ed8;border-color:#1d4ed8;color:#fff}.small{font-size:.875rem;color:#555}`

var consentTemplate = template.Must(template.New("consent").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Allow access?</title><style>` + consentStyle + `</style></head>
<body>
<main>
<h1>An application asks to act for you</h1>
<p class="host">{{.ClientHost}}</p>
<p class="claim">It calls itself “{{.ClientName}}”. That name is the application's own claim; FlowCatalyst has not checked it. The application is identified by <code>{{.ClientID}}</code>.</p>
<p>When you answer, your browser goes to <strong>{{.RedirectHost}}</strong>.</p>
{{if .Loopback}}<p class="warn">This application runs on this computer. Allow it only if you started it yourself just now.</p>{{end}}
<p>It will act for you at <strong>{{.ResourceName}}</strong> (application <code>{{.Application}}</code>, <code>{{.Resource}}</code>) with these permissions:</p>
<ul>{{range .Permissions}}<li><code>{{.}}</code></li>{{end}}</ul>
{{if .Account}}<p class="small">Signed in as {{.Account}}.</p>{{end}}
<form method="post" action="/oauth/consent">
<input type="hidden" name="id" value="{{.ID}}">
<div class="actions">
<button class="allow" type="submit" name="decision" value="allow">Allow</button>
<button type="submit" name="decision" value="deny">Deny</button>
</div>
</form>
<p class="small">This request expires in {{.Minutes}} minutes. You are asked each time this application connects.</p>
</main>
</body>
</html>
`))

var consentMessageTemplate = template.Must(template.New("consent-message").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Approval</title><style>` + consentStyle + `</style></head>
<body><main><h1>Approval</h1><p>{{.}}</p></main></body>
</html>
`))
