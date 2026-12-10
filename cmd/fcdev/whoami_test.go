package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testUnsignedJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	b, _ := json.Marshal(claims)
	return hdr + "." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

func TestWhoamiCommandWithLoginProfileAndOpaqueToken(t *testing.T) {
	e := newFnTestEnv(t)

	const opaqueToken = "fc_at_0123456789abcdef0123456789abcdef0123456789a"
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/me" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(whoamiResponse{
			PrincipalID:     "prn_0HABC12345678",
			Name:            "Alice Ops",
			Email:           "alice@example.com",
			Tier:            "ANCHOR",
			Roles:           []string{"platform:super-admin", "ops:viewer"},
			AllApplications: true,
			Permissions:     []string{"platform:iam:user:read", "platform:iam:role:read"},
			SsoManaged:      true,
		})
	}))
	defer srv.Close()

	prof := &Profile{
		Name:     "np",
		Platform: srv.URL,
		Env:      envNP,
		Auth:     authLogin,
	}
	if err := saveProfiles(e.profiles, profileSet{"np": prof}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	meta := &loginMeta{
		Platform:         srv.URL,
		Subject:          "prn_0HABC12345678",
		Email:            "alice@example.com",
		Name:             "Alice Ops",
		LoginAt:          now,
		AccessExpiresAt:  now.Add(time.Hour),
		RefreshExpiresAt: now.Add(24 * time.Hour),
	}
	if err := storeLoginTokens("np", srv.URL, &loginTokens{
		AccessToken:  opaqueToken,
		RefreshToken: "ref_tok_123",
		ExpiresIn:    3600,
	}, meta); err != nil {
		t.Fatal(err)
	}

	// Default human output hides full permission list and shows count.
	var out, errBuf bytes.Buffer
	cmd := newWhoamiCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--profile", "np"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("whoami failed: %v (stderr: %s)", err, errBuf.String())
	}
	if gotAuth != "Bearer "+opaqueToken {
		t.Fatalf("Authorization header = %q, want %q", gotAuth, "Bearer "+opaqueToken)
	}
	s := out.String()
	for _, want := range []string{
		"Principal:    prn_0HABC12345678",
		"Email:        alice@example.com",
		"Tier:         ANCHOR",
		"Applications: * (all)",
		"Roles (2):    ops:viewer, platform:super-admin",
		"Permissions:  2 (pass --permissions to list)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("whoami output missing %q:\n%s", want, s)
		}
	}

	// --permissions prints each effective permission.
	out.Reset()
	cmd = newWhoamiCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--profile", "np", "--permissions"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("whoami --permissions failed: %v", err)
	}
	if !strings.Contains(out.String(), "  platform:iam:role:read\n  platform:iam:user:read\n") {
		t.Fatalf("expected sorted permissions list, got:\n%s", out.String())
	}

	// --json emits valid JSON on stdout (banner stays on stderr).
	out.Reset()
	cmd = newWhoamiCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--profile", "np", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("whoami --json failed: %v", err)
	}
	var parsed whoamiResponse
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("whoami --json not valid JSON: %v\n%s", err, out.String())
	}
	if parsed.PrincipalID != "prn_0HABC12345678" || parsed.Tier != "ANCHOR" || !parsed.AllApplications {
		t.Fatalf("unexpected JSON response: %+v", parsed)
	}
}

func TestMetaFromTokensHandlesOpaqueAccessToken(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	idTok := testUnsignedJWT(map[string]any{
		"sub":   "prn_opaque_1",
		"email": "dev@example.com",
		"name":  "Dev User",
	})
	refExp := int64(3600 * 24 * 7)
	meta := metaFromTokens("https://platform.example.com", &loginTokens{
		AccessToken:      "fc_at_0123456789abcdef0123456789abcdef0123456789a",
		IDToken:          idTok,
		ExpiresIn:        3600,
		RefreshExpiresIn: &refExp,
	}, now, nil)
	if meta.Subject != "prn_opaque_1" || meta.Email != "dev@example.com" || meta.Name != "Dev User" {
		t.Fatalf("unexpected meta from opaque access_token + JWT id_token: %+v", meta)
	}
}
