package pages

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// selectHTML is the <select name="..."> element of a rendered form.
func selectHTML(t *testing.T, body, name string) string {
	t.Helper()
	i := strings.Index(body, `name="`+name+`"`)
	if i < 0 {
		t.Fatalf("no select %q in:\n%s", name, body)
	}
	j := strings.Index(body[i:], "</select>")
	if j < 0 {
		t.Fatalf("select %q is not closed", name)
	}
	return body[i : i+j]
}

const (
	idAlgName     = "idTokenSignedResponseAlg"
	accessAlgName = "accessTokenSignedResponseAlg"
	mldsaLabel    = "ML-DSA-65 (post-quantum)"
	mldsaOffLabel = "ML-DSA-65 (not enabled on this platform)"
)

// With ML-DSA-65 on, both selects offer it exactly as before.
func TestOAuthClientFormOffersMLDSAWhenEnabled(t *testing.T) {
	h := newOCHarness()
	form := h.do(t, anchorAdmin(), req{target: "/ui/oauth-clients/new", datastar: true})
	for _, name := range []string{idAlgName, accessAlgName} {
		sel := selectHTML(t, form, name)
		mustContain(t, sel, mldsaLabel, `value="ML-DSA-65"`)
		mustNotContain(t, sel, "not enabled")
	}
}

// With it off, neither select offers it; the other options stay.
func TestOAuthClientFormHidesMLDSAWhenNotEnabled(t *testing.T) {
	h := newOCHarness()
	h.algs = platformauth.SigningAlgs{}
	form := h.do(t, anchorAdmin(), req{target: "/ui/oauth-clients/new", datastar: true})
	id := selectHTML(t, form, idAlgName)
	mustContain(t, id, "RS256 (default)", "EdDSA (Ed25519)")
	mustNotContain(t, id, "ML-DSA-65")
	access := selectHTML(t, form, accessAlgName)
	mustContain(t, access, "Platform default", "RS256")
	mustNotContain(t, access, "ML-DSA-65")

	// A client that stores neither shows neither on edit.
	edit := h.do(t, anchorAdmin(), req{target: "/ui/oauth-clients/oc_1/edit", datastar: true})
	mustNotContain(t, selectHTML(t, edit, idAlgName), "ML-DSA-65")
	mustNotContain(t, selectHTML(t, edit, accessAlgName), "ML-DSA-65")
}

// A client that already stores ML-DSA-65 keeps the option, labelled, in that
// select only.
func TestOAuthClientFormShowsAStoredMLDSAWhenNotEnabled(t *testing.T) {
	h := newOCHarness()
	h.algs = platformauth.SigningAlgs{}
	h.store.clients[0].IDTokenSignedResponseAlg = platformauth.IDTokenAlgMLDSA65
	edit := h.do(t, anchorAdmin(), req{target: "/ui/oauth-clients/oc_1/edit", datastar: true})
	id := selectHTML(t, edit, idAlgName)
	mustContain(t, id, mldsaOffLabel)
	mustNotContain(t, id, mldsaLabel)
	mustNotContain(t, selectHTML(t, edit, accessAlgName), "ML-DSA-65")

	h.store.clients[0].IDTokenSignedResponseAlg = ""
	h.store.clients[0].AccessTokenSignedResponseAlg = platformauth.AccessTokenAlgMLDSA65
	edit = h.do(t, anchorAdmin(), req{target: "/ui/oauth-clients/oc_1/edit", datastar: true})
	mustContain(t, selectHTML(t, edit, accessAlgName), mldsaOffLabel)
	mustNotContain(t, selectHTML(t, edit, idAlgName), "ML-DSA-65")
}

// Saving the stored value is refused by the use case, and the form shows its
// message on that field and keeps the labelled option.
func TestOAuthClientFormShowsTheRefusalOnTheField(t *testing.T) {
	h := newOCHarness()
	h.algs = platformauth.SigningAlgs{}
	h.store.clients[0].IDTokenSignedResponseAlg = platformauth.IDTokenAlgMLDSA65
	h.ops.err = usecase.Validation("SIGNING_ALG_NOT_ENABLED", "ML-DSA-65 is not enabled on this platform (FC_JWT_MLDSA_ENABLED)")

	body := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/oauth-clients/oc_1/edit", datastar: true, form: url.Values{
		"clientName": {"Orders"}, "redirectUris": {"https://o.example.com/cb"}, "grantTypes": {"authorization_code"}, "drawer": {"oc_1"},
		idAlgName: {"ML-DSA-65"}, accessAlgName: {""},
	}})
	mustContain(t, body, "ML-DSA-65 is not enabled on this platform (FC_JWT_MLDSA_ENABLED)", `id="oc-form-id-token-signed-response-alg-err"`, mldsaOffLabel)
	mustNotContain(t, body, `id="oc-form-access-token-signed-response-alg-err"`)
	if n := strings.Count(body, "FC_JWT_MLDSA_ENABLED)"); n != 1 {
		t.Errorf("the message appears %d times, want once (on the id token field only):\n%s", n, body)
	}

	// Create: the access token field.
	h.ops.created = nil
	create := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/oauth-clients/new", datastar: true, form: url.Values{
		"clientName": {"X"}, "clientType": {"PUBLIC"}, "redirectUris": {"https://a.example.com/cb"}, "grantTypes": {"authorization_code"},
		accessAlgName: {"ML-DSA-65"},
	}})
	mustContain(t, create, "ML-DSA-65 is not enabled on this platform (FC_JWT_MLDSA_ENABLED)", `id="oc-form-access-token-signed-response-alg-err"`, mldsaOffLabel)
	mustNotContain(t, create, `id="oc-form-id-token-signed-response-alg-err"`)
	if n := strings.Count(create, "FC_JWT_MLDSA_ENABLED)"); n != 1 {
		t.Errorf("create: the message appears %d times, want once:\n%s", n, create)
	}
}
