package oauthapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

// Resource indicators (RFC 8707, docs/mcp-auth-spec.md section 3). A client
// names the protected resource it wants a token for with the resource
// parameter on /oauth/authorize and /oauth/token; the token's aud is then that
// resource and its authority is narrowed to the application that declared it.

// ResourceFinder resolves a declared protected resource by its canonical URI
// (nil when none is declared). Satisfied by *oauthresource.Repository.
type ResourceFinder interface {
	FindByURI(ctx context.Context, uri string) (*oauthresource.Resource, error)
}

// errEmptyGrant: the principal holds no permission of the resource's
// application (within what was asked), so no token is issued.
var errEmptyGrant = errors.New("no permission of the resource's application is granted")

// invalidTarget is the RFC 8707 refusal of a resource.
func invalidTarget(desc string) *oauthError {
	return newOAuthError(http.StatusBadRequest, "invalid_target", desc)
}

// isPlatform reports whether canonical names the platform itself: a resource
// equal to the issuer asks for today's platform token (spec section 3.1).
func (s *State) isPlatform(canonical string) bool {
	c, err := oauthresource.Canonical(s.BaseURL)
	return err == nil && c == canonical
}

// requestedResource resolves the resource parameters of a request (spec
// section 3.1): none, or the issuer, is the platform (nil, nil); more than one,
// a value that is not acceptable or a URI no application declared is
// invalid_target.
func (s *State) requestedResource(ctx context.Context, values []string) (*oauthresource.Resource, *oauthError) {
	switch {
	case len(values) == 0:
		return nil, nil
	case len(values) > 1:
		return nil, invalidTarget("One resource per request")
	}
	canonical, err := oauthresource.Canonical(values[0])
	if err != nil {
		return nil, invalidTarget("The resource " + err.Error())
	}
	if s.isPlatform(canonical) {
		return nil, nil
	}
	if s.Resources == nil {
		return nil, invalidTarget("Unknown resource")
	}
	res, err := s.Resources.FindByURI(ctx, canonical)
	if err != nil {
		return nil, newOAuthError(http.StatusInternalServerError, "server_error", "")
	}
	if res == nil {
		return nil, invalidTarget("Unknown resource")
	}
	return res, nil
}

// boundResource resolves the resource a code or a refresh family is bound to
// against the resource parameters of the token request: a parameter must name
// the bound resource (or the platform, when nothing is bound); a grant cannot
// gain a resource it was not authorized for, nor change it.
func (s *State) boundResource(ctx context.Context, bound *string, requested []string) (*oauthresource.Resource, *oauthError) {
	if oerr := checkBoundResource(s, bound, requested); oerr != nil {
		return nil, oerr
	}
	if bound == nil {
		return nil, nil
	}
	if s.Resources == nil {
		return nil, newOAuthError(http.StatusBadRequest, "invalid_grant", "The resource is no longer declared")
	}
	res, err := s.Resources.FindByURI(ctx, *bound)
	if err != nil {
		return nil, newOAuthError(http.StatusInternalServerError, "server_error", "")
	}
	if res == nil {
		return nil, newOAuthError(http.StatusBadRequest, "invalid_grant", "The resource is no longer declared")
	}
	return res, nil
}

// checkBoundResource is boundResource's comparison alone (no lookup), so the
// refresh grant can run it before the rotation consumes the token.
func checkBoundResource(s *State, bound *string, requested []string) *oauthError {
	if len(requested) > 1 {
		return invalidTarget("One resource per request")
	}
	if len(requested) == 0 {
		return nil
	}
	canonical, err := oauthresource.Canonical(requested[0])
	if err != nil {
		return invalidTarget("The resource " + err.Error())
	}
	switch {
	case bound == nil && s.isPlatform(canonical):
		return nil
	case bound == nil || canonical != *bound:
		return invalidTarget("The grant was not issued for this resource")
	}
	return nil
}

// resourceAllowedFor is the rule of spec section 3.2 in a person's name: a
// metadata client always (the person consents), a registered client only
// when flagged apiAccess, and only for an application among its
// applicationIds when it has any.
func resourceAllowedFor(client *auth.OAuthClient, res *oauthresource.Resource) bool {
	if client != nil && client.MetadataDocument {
		return true // after the person's consent (section 4.6)
	}
	if client == nil || !client.APIAccess {
		return false
	}
	return len(client.ApplicationIDs) == 0 || slices.Contains(client.ApplicationIDs, res.ApplicationID)
}

// resourceGrant narrows p to the resource's application (spec section 3.3):
// only the roles of that application, applications = it when p reaches it,
// all_applications off; and the permissions those roles grant, intersected
// with the requested permission scopes when any were requested. An empty
// result is errEmptyGrant.
func (s *State) resourceGrant(ctx context.Context, p *principal.Principal, res *oauthresource.Resource, requestedScope string) (*principal.Principal, []string, error) {
	if s.FilterRolesForApplications == nil || s.FlattenPermissions == nil {
		return nil, nil, errors.New("resource tokens need role narrowing and permission flattening wired")
	}
	kept, err := s.FilterRolesForApplications(ctx, roleNamesOf(p), []string{res.ApplicationID})
	if err != nil {
		return nil, nil, err
	}
	keep := make(map[string]struct{}, len(kept))
	for _, n := range kept {
		keep[n] = struct{}{}
	}
	narrowed := *p
	narrowed.Roles = nil
	for _, ra := range p.Roles {
		if _, ok := keep[ra.Role.String()]; ok {
			narrowed.Roles = append(narrowed.Roles, ra)
		}
	}
	narrowed.AllApplications = false
	narrowed.AccessibleApplicationIDs = ids.Typed[ids.ApplicationID](intersectApps(p, []string{res.ApplicationID}))
	if len(narrowed.Roles) == 0 {
		return &narrowed, nil, errEmptyGrant
	}
	granted, _, err := s.grantedScope(ctx, &narrowed, requestedScope)
	if err != nil {
		return nil, nil, err
	}
	if len(granted) == 0 {
		return &narrowed, nil, errEmptyGrant
	}
	return &narrowed, granted, nil
}

// mintResourceToken mints the token of spec section 3.3 for p at res. azp is
// the client for an interactive grant ("" for client_credentials). alg is the
// client's access_token_signed_response_alg ("" = the platform default).
func (s *State) mintResourceToken(ctx context.Context, p *principal.Principal, res *oauthresource.Resource, requestedScope, azp, alg string) (string, []string, error) {
	narrowed, granted, err := s.resourceGrant(ctx, p, res, requestedScope)
	if err != nil {
		return "", nil, err
	}
	tok, err := s.Auth.GenerateResourceAccessTokenAlg(narrowed, granted, azp, res.URI, alg)
	if err != nil {
		return "", nil, err
	}
	return tok, granted, nil
}

// resourceScopeResponse is the token response's scope for a resource token:
// the OIDC flow scopes that were asked for, then the granted permissions.
func resourceScopeResponse(requested string, granted []string) *string {
	out := make([]string, 0, len(granted)+2)
	for f := range strings.FieldsSeq(requested) {
		if _, reserved := oidcReservedScopes[f]; reserved && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	out = append(out, granted...)
	return scopeResponse(out)
}
