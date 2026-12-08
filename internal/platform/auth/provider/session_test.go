package provider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
)

func testProvider(t *testing.T, s *sessionstore.Store) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	p, err := NewProvider(Config{Issuer: "flowcatalyst", Audience: "flowcatalyst", SigningKey: pemKey, Sessions: s}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A handle-shaped value is never an API bearer, and the refusal never reaches the
// database: the store here sits on a nil pool and would panic on any query.
func TestBearerRefusesHandleWithoutLookup(t *testing.T) {
	p := testProvider(t, sessionstore.New(nil))
	if _, err := p.ValidateBearerToken(context.Background(), strings.Repeat("A", 43)); err == nil {
		t.Fatal("a handle must be refused as a Bearer token")
	}
}

// A value that is neither a handle nor a JWT never reaches the database either.
func TestMalformedCookieValueNeverReachesDatabase(t *testing.T) {
	p := testProvider(t, sessionstore.New(nil))
	for _, v := range []string{"", "x", strings.Repeat("A", 42), strings.Repeat("A", 44), strings.Repeat("A", 42) + "=", strings.Repeat("A", 42) + "."} {
		if _, err := p.ValidateSessionToken(context.Background(), v); err == nil {
			t.Fatalf("%q must be refused", v)
		}
	}
}

func TestEndSessionIgnoresNonHandles(t *testing.T) {
	p := testProvider(t, sessionstore.New(nil))
	p.EndSession(context.Background(), "a.b.c") // a legacy JWT: no-op, no query
	p.EndSession(context.Background(), "")
	var nilP *Provider
	nilP.EndSession(context.Background(), strings.Repeat("A", 43))
}

func TestMintWithoutStoreFails(t *testing.T) {
	p := testProvider(t, nil)
	if _, err := p.MintSessionToken(context.Background(), "prn_x", 0); err == nil {
		t.Fatal("minting a session without a store must fail")
	}
}
