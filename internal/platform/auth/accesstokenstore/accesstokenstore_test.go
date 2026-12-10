package accesstokenstore

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
)

func TestIsOpaqueToken(t *testing.T) {
	tok, err := newRawToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != TokenLen || !IsOpaqueToken(tok) {
		t.Fatalf("fresh token must be %d chars matching IsOpaqueToken, got %q", TokenLen, tok)
	}
	if sessionstore.IsHandle(tok) {
		t.Fatalf("opaque bearer token must never match sessionstore.IsHandle: %q", tok)
	}

	body := tok[len(Prefix):]
	if !sessionstore.IsHandle(body) {
		t.Fatalf("43-char bare body looks like a session handle, so bare handles must not match IsOpaqueToken")
	}
	for name, s := range map[string]string{
		"empty":         "",
		"bare-session":  body,
		"wrong-prefix":  "fc_st_" + body,
		"short":         tok[:TokenLen-1],
		"long":          tok + "A",
		"dot":           Prefix + body[:20] + "." + body[21:],
		"padding":       Prefix + body[:42] + "=",
		"plus":          Prefix + body[:10] + "+" + body[11:],
		"slash":         Prefix + body[:10] + "/" + body[11:],
		"space":         Prefix + body[:10] + " " + body[11:],
		"newline":       Prefix + body[:42] + "\n",
		"jwt":           strings.Repeat("a", 20) + "." + strings.Repeat("b", 10) + "." + strings.Repeat("c", 10),
		"jwt-with-pref": Prefix + "aaaa.bbbb.cccc",
	} {
		if IsOpaqueToken(s) {
			t.Errorf("%s: %q must not match IsOpaqueToken", name, s)
		}
	}
}

func TestHashIsSHA256OfRaw(t *testing.T) {
	raw := Prefix + strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(raw))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if got := Hash(raw); got != want || strings.ContainsAny(got, "=+/") {
		t.Fatalf("Hash = %q, want %q", got, want)
	}
}

func TestTokensAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		tok, err := newRawToken()
		if err != nil {
			t.Fatal(err)
		}
		if seen[tok] {
			t.Fatal("duplicate token")
		}
		seen[tok] = true
	}
}
