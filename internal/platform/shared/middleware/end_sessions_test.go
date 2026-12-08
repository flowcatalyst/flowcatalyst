package middleware

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
)

type fakeEnder struct{ ended []string }

func (f *fakeEnder) EndSession(_ context.Context, token string) { f.ended = append(f.ended, token) }

func TestEndRequestSessionsEndsBothNames(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	r.AddCookie(&http.Cookie{Name: HostSessionCookieName, Value: "host-handle"})
	r.AddCookie(&http.Cookie{Name: SessionCookieName, Value: " old-handle "})
	f := &fakeEnder{}
	EndRequestSessions(r, f)
	if len(f.ended) != 2 || f.ended[0] != "host-handle" || f.ended[1] != "old-handle" {
		t.Fatalf("ended = %v", f.ended)
	}
}

func TestEndRequestSessionsNoCookieAndNilEnder(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	f := &fakeEnder{}
	EndRequestSessions(r, f)
	EndRequestSessions(r, nil)
	if len(f.ended) != 0 {
		t.Fatalf("ended = %v", f.ended)
	}
}

// A handle on the Bearer transport is refused before any session lookup: the
// provider here holds a store on a nil pool, which would panic on a query.
func TestBearerTransportRefusesHandleWithoutLookup(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	prov, err := provider.NewProvider(provider.Config{
		Issuer: "flowcatalyst", Audience: "flowcatalyst", SigningKey: pemKey, Sessions: sessionstore.New(nil),
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handle := strings.Repeat("A", 43)
	if _, err := validateCredential(context.Background(), prov, handle, false); err == nil {
		t.Fatal("a handle must be refused as a Bearer token")
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+handle)
	if _, present, err := AuthenticateRequest(context.Background(), prov, r); err == nil || present {
		t.Fatalf("AuthenticateRequest: present=%v err=%v", present, err)
	}
}
