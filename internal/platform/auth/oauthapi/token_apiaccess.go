package oauthapi

import (
	"context"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
)

// mintInteractiveAccessToken picks the access-token shape for an interactive
// login (authorization_code and its refresh). Default: an identity-only
// token (token_use=identity, rejected as an API bearer). For an OAuth client
// flagged apiAccess — trusted first-party apps opted in per client — it
// mints an authority-bearing token (token_use=api) narrowed to the client:
//
//   - fcdev-cli (when State.AccessTokens is wired): mints an opaque
//     "fc_at_..." platform bearer token in iam_access_tokens linked to
//     tokenFamily so roles/permissions resolve live from the authority cache
//     (intersected with ScopeMask when permission scopes were explicitly
//     requested), the Authorization header stays 49 bytes regardless of role
//     count, and /oauth/revoke or deactivation cuts it off immediately.
//   - Other apiAccess clients: mints a JWT narrowed to the client's
//     ApplicationIDs (or unscoped without dumping the flattened permission
//     ceiling into scope when no permission scopes were explicitly requested).
func (s *State) mintInteractiveAccessToken(ctx context.Context, p *principal.Principal, client *auth.OAuthClient, requestedScope string) (string, error) {
	return s.mintInteractiveAccessTokenWithFamily(ctx, p, client, requestedScope, "")
}

func (s *State) mintInteractiveAccessTokenWithFamily(ctx context.Context, p *principal.Principal, client *auth.OAuthClient, requestedScope, tokenFamily string) (string, error) {
	tok, err := s.mintInteractiveAccessTokenFor(ctx, p, client, requestedScope, tokenFamily)
	if client != nil {
		logUnavailableAccessTokenAlg(ctx, err, client.ClientID, client.AccessTokenSignedResponseAlg)
	}
	return tok, err
}

func (s *State) mintInteractiveAccessTokenFor(ctx context.Context, p *principal.Principal, client *auth.OAuthClient, requestedScope, tokenFamily string) (string, error) {
	if client == nil {
		return s.Auth.GenerateIdentityAccessToken(p)
	}
	if !client.APIAccess {
		return s.Auth.GenerateIdentityAccessTokenFor(p, client.ClientID, client.AccessTokenSignedResponseAlg)
	}
	if client.ClientID == auth.FcdevCLIClientID && s.AccessTokens != nil {
		granted, explicit, err := s.grantedScope(ctx, p, requestedScope)
		if err != nil {
			return "", err
		}
		if explicit && len(granted) == 0 {
			return "", errEmptyGrant
		}
		var mask []string
		if explicit {
			mask = granted
		}
		ttl := time.Duration(s.Auth.AccessTokenTTLSecs()) * time.Second
		if ttl <= 0 {
			ttl = time.Hour
		}
		raw, _, err := s.AccessTokens.Create(ctx, accesstokenstore.CreateParams{
			PrincipalID:   string(p.ID),
			OAuthClientID: client.ClientID,
			TokenFamily:   tokenFamily,
			ScopeMask:     mask,
			TTL:           ttl,
		})
		return raw, err
	}
	narrowed := p
	if len(client.ApplicationIDs) > 0 && s.FilterRolesForApplications != nil {
		kept, err := s.FilterRolesForApplications(ctx, roleNamesOf(p), client.ApplicationIDs)
		if err != nil {
			return "", err
		}
		keep := make(map[string]struct{}, len(kept))
		for _, n := range kept {
			keep[n] = struct{}{}
		}
		clone := *p
		clone.Roles = nil
		for _, ra := range p.Roles {
			if _, ok := keep[ra.Role.String()]; ok {
				clone.Roles = append(clone.Roles, ra)
			}
		}
		clone.AllApplications = false
		clone.AccessibleApplicationIDs = ids.Typed[ids.ApplicationID](intersectApps(p, client.ApplicationIDs))
		narrowed = &clone
	}
	granted, explicit, err := s.grantedScope(ctx, narrowed, requestedScope)
	if err != nil {
		return "", err
	}
	if len(client.ApplicationIDs) == 0 && !explicit {
		granted = nil
	}
	return s.Auth.GenerateAccessTokenWithScopeFor(narrowed, granted, client.ClientID, client.AccessTokenSignedResponseAlg)
}

// intersectApps returns the client's application ids the user can actually
// access: all of them when the user holds AllApplications, else the
// intersection with the user's explicit access list.
func intersectApps(p *principal.Principal, clientApps []string) []string {
	if p.AllApplications {
		return append([]string(nil), clientApps...)
	}
	userApps := make(map[string]struct{}, len(p.AccessibleApplicationIDs))
	for _, id := range p.AccessibleApplicationIDs {
		userApps[string(id)] = struct{}{}
	}
	out := make([]string, 0, len(clientApps))
	for _, id := range clientApps {
		if _, ok := userApps[id]; ok {
			out = append(out, id)
		}
	}
	return out
}
