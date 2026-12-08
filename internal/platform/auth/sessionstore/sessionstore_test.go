package sessionstore

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestIsHandle(t *testing.T) {
	h, err := newHandle()
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 43 || !IsHandle(h) {
		t.Fatalf("a fresh handle must be 43 base64url characters, got %q", h)
	}
	for name, s := range map[string]string{
		"empty":     "",
		"short":     h[:42],
		"long":      h + "A",
		"dot":       h[:20] + "." + h[21:],
		"padding":   h[:42] + "=",
		"plus":      h[:10] + "+" + h[11:],
		"slash":     h[:10] + "/" + h[11:],
		"space":     h[:10] + " " + h[11:],
		"newline":   h[:42] + "\n",
		"non-ascii": h[:42] + "é",
		"jwt":       strings.Repeat("a", 20) + "." + strings.Repeat("b", 10) + "." + strings.Repeat("c", 10),
	} {
		if IsHandle(s) {
			t.Errorf("%s: %q must not look like a handle", name, s)
		}
	}
}

func TestHashIsSHA256OfASCII(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if got := Hash("abc"); got != want || strings.ContainsAny(got, "=+/") {
		t.Fatalf("Hash = %q, want %q", got, want)
	}
}

func TestHandlesAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		h, _ := newHandle()
		if seen[h] {
			t.Fatal("duplicate handle")
		}
		seen[h] = true
	}
}
