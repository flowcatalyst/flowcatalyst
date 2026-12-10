package oauthapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
)

// fixedCeiling returns a State whose FlattenPermissions always yields the given
// permission set, isolating grantedScope's narrowing logic from role lookups.
func fixedCeiling(ceiling ...string) *State {
	return &State{
		FlattenPermissions: func(context.Context, []string) ([]string, error) {
			return ceiling, nil
		},
	}
}

func sortedEqual(a, b []string) bool {
	a = append([]string(nil), a...)
	b = append([]string(nil), b...)
	slices.Sort(a)
	slices.Sort(b)
	return reflect.DeepEqual(a, b)
}

func TestGrantedScope(t *testing.T) {
	ceiling := []string{
		"platform:messaging:event-type:view",
		"platform:messaging:event-type:create",
		"platform:billing:invoice:read",
	}
	clientUser := func() *principal.Principal { return principal.NewUser("u@example.com", principal.ScopeClient) }

	t.Run("unwired returns no scope", func(t *testing.T) {
		s := &State{} // FlattenPermissions nil
		granted, explicit, err := s.grantedScope(context.Background(), clientUser(), "platform:messaging:event-type:view")
		if err != nil || explicit || granted != nil {
			t.Fatalf("got (%v, %v, %v), want (nil, false, nil)", granted, explicit, err)
		}
	})

	t.Run("omitted scope returns full ceiling", func(t *testing.T) {
		s := fixedCeiling(ceiling...)
		granted, explicit, err := s.grantedScope(context.Background(), clientUser(), "")
		if err != nil {
			t.Fatal(err)
		}
		if explicit {
			t.Error("explicit should be false when no scope requested")
		}
		if !sortedEqual(granted, ceiling) {
			t.Errorf("granted = %v, want full ceiling %v", granted, ceiling)
		}
	})

	t.Run("requested subset is intersected", func(t *testing.T) {
		s := fixedCeiling(ceiling...)
		granted, explicit, err := s.grantedScope(context.Background(), clientUser(),
			"platform:messaging:event-type:view platform:billing:invoice:read")
		if err != nil {
			t.Fatal(err)
		}
		if !explicit {
			t.Error("explicit should be true")
		}
		want := []string{"platform:messaging:event-type:view", "platform:billing:invoice:read"}
		if !sortedEqual(granted, want) {
			t.Errorf("granted = %v, want %v", granted, want)
		}
	})

	t.Run("unheld permission is dropped, never escalates", func(t *testing.T) {
		s := fixedCeiling(ceiling...)
		granted, explicit, err := s.grantedScope(context.Background(), clientUser(),
			"platform:messaging:event-type:view platform:iam:role:delete")
		if err != nil {
			t.Fatal(err)
		}
		if !explicit {
			t.Error("explicit should be true")
		}
		// The unheld iam:role:delete must NOT appear.
		want := []string{"platform:messaging:event-type:view"}
		if !sortedEqual(granted, want) {
			t.Errorf("granted = %v, want %v (no escalation)", granted, want)
		}
	})

	t.Run("requesting only unheld permissions intersects to empty", func(t *testing.T) {
		s := fixedCeiling(ceiling...)
		granted, explicit, err := s.grantedScope(context.Background(), clientUser(), "platform:iam:role:delete")
		if err != nil {
			t.Fatal(err)
		}
		if !explicit || len(granted) != 0 {
			t.Errorf("got (%v, explicit=%v), want (empty, explicit=true) so caller can reject", granted, explicit)
		}
	})

	t.Run("OIDC flow scopes are ignored for narrowing", func(t *testing.T) {
		s := fixedCeiling(ceiling...)
		granted, explicit, err := s.grantedScope(context.Background(), clientUser(), "openid profile offline_access")
		if err != nil {
			t.Fatal(err)
		}
		// No permission scopes requested → full ceiling, not a rejection.
		if explicit {
			t.Error("OIDC-only request must not count as an explicit permission request")
		}
		if !sortedEqual(granted, ceiling) {
			t.Errorf("granted = %v, want full ceiling", granted)
		}
	})

	t.Run("wildcard ceiling covers concrete request", func(t *testing.T) {
		s := fixedCeiling("platform:*:*:*")
		granted, _, err := s.grantedScope(context.Background(), clientUser(), "platform:messaging:event-type:view")
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"platform:messaging:event-type:view"}
		if !sortedEqual(granted, want) {
			t.Errorf("granted = %v, want %v", granted, want)
		}
	})

	t.Run("anchor is bounded by its ceiling like any other tier", func(t *testing.T) {
		// Anchor tier is no longer a scope bypass: the claim must describe the
		// permissions the principal's roles actually grant, so downstream
		// consumers reading `scope` see real authority. (Anchor still
		// short-circuits the platform's own gates in auth.requirePermission —
		// a separate, deliberate bypass.)
		s := fixedCeiling()
		anchor := principal.NewUser("a@example.com", principal.ScopeAnchor)
		granted, explicit, err := s.grantedScope(context.Background(), anchor, "platform:iam:role:delete")
		if err != nil {
			t.Fatal(err)
		}
		if !explicit || len(granted) != 0 {
			t.Errorf("anchor granted = %v (explicit=%v), want nothing from an empty ceiling", granted, explicit)
		}
	})

	t.Run("anchor with a super-admin role keeps the wildcard grant", func(t *testing.T) {
		// The escape hatch is a real wildcard permission on a role, not the
		// tier — an anchor holding platform:*:*:* still gets what it asks for.
		s := fixedCeiling("platform:*:*:*")
		anchor := principal.NewUser("a@example.com", principal.ScopeAnchor)
		granted, _, err := s.grantedScope(context.Background(), anchor, "platform:iam:role:delete")
		if err != nil {
			t.Fatal(err)
		}
		if !sortedEqual(granted, []string{"platform:iam:role:delete"}) {
			t.Errorf("granted = %v, want the requested perm", granted)
		}
	})
}

func decodePayloadMap(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("malformed JWT: %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return m
}

// TestUnscopedTokensOmitPermissionCeiling guards against JWT header bloat
// (AWS ALB rejects any single request header over 16 KB): unscoped platform
// tokens (fcdev-cli interactive logins and unscoped client_credentials grants)
// carry the principal's roles and omit the flattened permission ceiling from
// the JWT scope claim, while explicit scope requests still narrow as before.
func TestUnscopedTokensOmitPermissionCeiling(t *testing.T) {
	manyPerms := make([]string, 500)
	for i := range manyPerms {
		manyPerms[i] = fmt.Sprintf("platform:domain%02d:resource%03d:manage", i/25, i)
	}

	s := &State{
		Auth: testAuthService(t),
		FlattenPermissions: func(context.Context, []string) ([]string, error) {
			return manyPerms, nil
		},
	}

	admin := principal.NewUser("super@example.com", principal.ScopeAnchor)
	admin.Roles = []serviceaccount.RoleAssignment{{Role: role.MustParseName("platform:super-admin")}}

	fcdevClient := &auth.OAuthClient{
		ClientID:  auth.FcdevCLIClientID,
		Active:    true,
		APIAccess: true,
	}

	t.Run("unscoped fcdev-cli token omits scope and stays compact", func(t *testing.T) {
		tok, err := s.mintInteractiveAccessToken(context.Background(), admin, fcdevClient, "openid email profile offline_access")
		if err != nil {
			t.Fatalf("mintInteractiveAccessToken: %v", err)
		}
		if len(tok) >= 4096 {
			t.Fatalf("token length = %d bytes, want < 4096", len(tok))
		}
		claims := decodePayloadMap(t, tok)
		if scope, _ := claims["scope"].(string); scope != "" {
			t.Errorf("scope = %q, want empty on unscoped fcdev-cli token", scope)
		}
		if roles := decodeRoles(t, tok); !sortedEqual(roles, []string{"platform:super-admin"}) {
			t.Errorf("roles = %v, want [platform:super-admin]", roles)
		}
	})

	t.Run("explicitly scoped fcdev-cli token still embeds narrowed scope", func(t *testing.T) {
		want := manyPerms[0]
		tok, err := s.mintInteractiveAccessToken(context.Background(), admin, fcdevClient, "openid "+want+" platform:nope:none:none")
		if err != nil {
			t.Fatalf("mintInteractiveAccessToken: %v", err)
		}
		claims := decodePayloadMap(t, tok)
		if scope, _ := claims["scope"].(string); scope != want {
			t.Errorf("scope = %q, want %q", scope, want)
		}
	})

	t.Run("unscoped client_credentials token omits scope and stays compact", func(t *testing.T) {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
		s.mintClientCredentialsToken(rr, req, admin, tokenRequest{GrantType: "client_credentials"}, nil,
			loginattempt.AttemptServiceAccountToken, "the service account's granted permissions")
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var resp TokenResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.AccessToken) >= 4096 {
			t.Fatalf("token length = %d bytes, want < 4096", len(resp.AccessToken))
		}
		if resp.Scope != nil && *resp.Scope != "" {
			t.Errorf("response scope = %q, want empty", *resp.Scope)
		}
		claims := decodePayloadMap(t, resp.AccessToken)
		if scope, _ := claims["scope"].(string); scope != "" {
			t.Errorf("jwt scope = %q, want empty", scope)
		}
		if roles := decodeRoles(t, resp.AccessToken); !sortedEqual(roles, []string{"platform:super-admin"}) {
			t.Errorf("roles = %v, want [platform:super-admin]", roles)
		}
	})

	t.Run("explicitly scoped client_credentials token embeds only requested permissions", func(t *testing.T) {
		want := manyPerms[7]
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
		s.mintClientCredentialsToken(rr, req, admin, tokenRequest{
			GrantType: "client_credentials",
			Scope:     want + " platform:unheld:item:delete",
		}, nil, loginattempt.AttemptServiceAccountToken, "the service account's granted permissions")
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var resp TokenResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		claims := decodePayloadMap(t, resp.AccessToken)
		if scope, _ := claims["scope"].(string); scope != want {
			t.Errorf("jwt scope = %q, want %q", scope, want)
		}
	})
}
