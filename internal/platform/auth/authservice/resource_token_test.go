package authservice

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// A token for a protected resource (docs/mcp-auth-spec.md section 3.3) has the
// resource as aud and is refused by the platform's own validation; a resource
// equal to the platform audience is no resource.
func TestGenerateResourceAccessToken(t *testing.T) {
	svc := newRS256(t)
	tok, err := svc.GenerateResourceAccessToken(anchorUser(), []string{"shop:order:view"}, "oac_agent", "https://shop.example/mcp")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	claims := decodePayload(t, tok)
	if claims["aud"] != "https://shop.example/mcp" {
		t.Errorf("aud = %v", claims["aud"])
	}
	if claims["token_use"] != "api" || claims["azp"] != "oac_agent" || claims["scope"] != "shop:order:view" {
		t.Errorf("claims = %v", claims)
	}
	if _, err := svc.ValidateToken(tok); err == nil {
		t.Error("the platform accepted a token for another audience")
	}
	for _, bad := range []string{"", svc.config.Audience} {
		if _, err := svc.GenerateResourceAccessToken(anchorUser(), nil, "", bad); err == nil {
			t.Errorf("resource %q minted", bad)
		}
	}
}

func decodePayload(t *testing.T, tok string) map[string]any {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %q", tok)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
