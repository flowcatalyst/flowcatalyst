package oauthapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
)

// validateAccessToken validates either an opaque "fc_at_..." platform bearer
// token (via State.ValidateOpaqueToken) or a JWT access token (via State.Auth).
func (s *State) validateAccessToken(ctx context.Context, raw string) (*authservice.AccessTokenClaims, error) {
	if accesstokenstore.IsOpaqueToken(raw) {
		if s.ValidateOpaqueToken == nil {
			return nil, errors.New("opaque access tokens are not configured")
		}
		return s.ValidateOpaqueToken(ctx, raw)
	}
	return s.Auth.ValidateToken(raw)
}

// RegisterIntrospectRoutes mounts POST /oauth/introspect.
func (s *State) RegisterIntrospectRoutes(r chi.Router) {
	r.Post("/oauth/introspect", s.Introspect)
}

// RegisterRevokeRoutes mounts POST /oauth/revoke.
func (s *State) RegisterRevokeRoutes(r chi.Router) {
	r.Post("/oauth/revoke", s.Revoke)
}

// authenticateClientOrBearer authorizes a call to a protected OAuth
// endpoint (introspect/revoke) via either a valid Bearer access token or
// client credentials (Basic header / body). It returns the authenticated OAuth
// client, or nil when the caller authenticated with a Bearer token (a bearer
// carries no OAuth client identity), plus the error (nil = authorized).
// bearerAllowed=false refuses the Bearer path (client credentials only).
func (s *State) authenticateClientOrBearer(r *http.Request, clientIDBody, clientSecretBody string, bearerAllowed bool) (*auth.OAuthClient, *oauthError) {
	if authHeader := r.Header.Get("Authorization"); authHeader != "" {
		if token := authservice.ExtractBearerToken(authHeader); token != "" {
			if !bearerAllowed {
				return nil, newOAuthError(http.StatusUnauthorized, "invalid_client", "Client authentication required")
			}
			if _, err := s.validateAccessToken(r.Context(), token); err != nil {
				return nil, newOAuthError(http.StatusUnauthorized, "invalid_token", "Token is invalid or expired")
			}
			return nil, nil
		}
		// A non-Bearer scheme (Basic ...) falls through to client auth.
	}
	client, errResp := s.authenticateClient(r, clientIDBody, clientSecretBody)
	if errResp != nil {
		return nil, errResp
	}
	return client, nil
}

// IntrospectResponse is the RFC 7662 result. Every field except `active`
// is omitted when absent.
type IntrospectResponse struct {
	Active        bool     `json:"active"`
	Sub           *string  `json:"sub,omitempty"`
	Scope         *string  `json:"scope,omitempty"`
	Tier          *string  `json:"tier,omitempty"`
	ClientID      *string  `json:"client_id,omitempty"`
	Email         *string  `json:"email,omitempty"`
	Name          *string  `json:"name,omitempty"`
	PrincipalType *string  `json:"type,omitempty"`
	Roles         []string `json:"roles,omitempty"`
	Exp           *int64   `json:"exp,omitempty"`
	Iat           *int64   `json:"iat,omitempty"`
	Iss           *string  `json:"iss,omitempty"`
	TokenType     *string  `json:"token_type,omitempty"`
}

// Introspect is POST /oauth/introspect (RFC 7662). It authenticates the
// caller, then echoes the token's claims when valid or {active:false}
// otherwise — always 200.
func (s *State) Introspect(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Malformed form body")
		return
	}
	if _, errResp := s.authenticateClientOrBearer(r, r.PostFormValue("client_id"), r.PostFormValue("client_secret"), !s.IntrospectClientAuthOnly); errResp != nil {
		errResp.write(w)
		return
	}

	claims, err := s.validateAccessToken(r.Context(), r.PostFormValue("token"))
	if err != nil {
		// RFC 7662: an inactive/unknown token is reported, not errored.
		writeJSON(w, http.StatusOK, IntrospectResponse{Active: false})
		return
	}

	resp := IntrospectResponse{
		Active:        true,
		Sub:           new(claims.Subject),
		Tier:          new(claims.Tier),
		Email:         claims.Email,
		Name:          new(claims.Name),
		PrincipalType: new(claims.PrincipalType),
		Roles:         claims.Roles,
		Iss:           new(claims.Issuer),
		TokenType:     new("Bearer"),
	}
	// RFC 7662 `scope` carries the token's granted scopes (now permissions).
	if claims.Scope != "" {
		resp.Scope = new(claims.Scope)
	}
	if len(claims.Clients) > 0 {
		resp.ClientID = new(claims.Clients[0])
	}
	if claims.ExpiresAt != nil {
		resp.Exp = new(claims.ExpiresAt.Unix())
	}
	if claims.IssuedAt != nil {
		resp.Iat = new(claims.IssuedAt.Unix())
	}
	writeJSON(w, http.StatusOK, resp)
}

// Revoke is POST /oauth/revoke (RFC 7009). It authenticates the caller then
// revokes either an opaque access token ("fc_at_...") directly, or a refresh
// token (plus any opaque access tokens in that refresh token's family). Always
// responds 200 per RFC 7009.
func (s *State) Revoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Malformed form body")
		return
	}
	client, errResp := s.authenticateClientOrBearer(r, r.PostFormValue("client_id"), r.PostFormValue("client_secret"), true)
	if errResp != nil {
		errResp.write(w)
		return
	}

	rawToken := r.PostFormValue("token")
	if accesstokenstore.IsOpaqueToken(rawToken) {
		if s.AccessTokens != nil {
			if client != nil && !s.RevokeAnyClient {
				if tok, err := s.AccessTokens.Lookup(r.Context(), rawToken); err == nil &&
					tok != nil && tok.OAuthClientID != "" && tok.OAuthClientID != client.ClientID {
					slog.Warn("oauth revoke: opaque access token belongs to another client; not revoked",
						"caller_client", client.ClientID, "token_client", tok.OAuthClientID)
					w.WriteHeader(http.StatusOK)
					return
				}
			}
			_, _ = s.AccessTokens.Revoke(r.Context(), rawToken)
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	// Refresh-token path (matched by hash). Best-effort; RFC 7009 mandates
	// 200 even when the token is unknown.
	tokenHash := grantstore.HashToken(rawToken)
	stored, findErr := s.RefreshTokens.FindByHash(r.Context(), tokenHash)
	// RFC 7009 §2.1: a client may only revoke tokens issued to it. A token
	// bound to another client is left alone (still 200, so the response
	// reveals nothing about the token). A Bearer caller has no client
	// identity and is not checked; tokens with no client binding (session /
	// legacy) are not checked.
	if client != nil && !s.RevokeAnyClient {
		if findErr == nil && stored != nil && stored.OAuthClientID != nil && *stored.OAuthClientID != client.ClientID {
			slog.Warn("oauth revoke: token belongs to another client; not revoked",
				"caller_client", client.ClientID, "token_client", *stored.OAuthClientID)
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	_, _ = s.RefreshTokens.RevokeByHash(r.Context(), tokenHash)
	if s.AccessTokens != nil && findErr == nil && stored != nil && stored.TokenFamily != nil && *stored.TokenFamily != "" {
		_, _ = s.AccessTokens.RevokeByFamily(r.Context(), *stored.TokenFamily)
	}
	w.WriteHeader(http.StatusOK)
}

// writeJSON renders v with the given status and Content-Type, without the
// no-store cache headers the token endpoint adds (introspect/revoke
// responses are cacheable per their RFCs).
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
