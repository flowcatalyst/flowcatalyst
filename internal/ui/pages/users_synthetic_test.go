package pages

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserCreateSynthetic_ImmediateToggleLockedDomainAndSuggestedName(t *testing.T) {
	h := newUsrHarness()
	h.users.genPassword = "AbCdEfGhIjKlMnOpQrStUvWxYz012345"
	h.syntheticDomain = func(context.Context) string { return "smoke.acme.test" }

	// 1. Opening Add User immediately shows the synthetic switch (before any email is typed)
	//    and keeps Create User disabled until the email domain check completes (or synthetic is toggled on).
	openBody := usrBody(t, h.do(t, anchorAdmin(), req{target: "/ui/users/new", datastar: true}))
	mustContain(t, openBody,
		"Mark as synthetic test user",
		"@smoke.acme.test",
		"/ui/users/synthetic-toggle",
		"data-on:input__debounce.350ms",
		`&#34;usrCreateReady&#34;:false`,
		`!$usrCreateReady`,
	)

	// 2. Toggling synthetic ON locks the domain to @smoke.acme.test, suggests local part
	//    from the entered name, shows naming guidance, reveals the client picker, hides the
	//    sign-in link switch, and immediately enables Create User via signals.
	toggleBody := usrBody(t, h.do(t, anchorAdmin(), req{
		target:   "/ui/users/synthetic-toggle?synthetic=1&name=Orders+Viewer",
		datastar: true,
	}))
	mustContain(t, toggleBody,
		`name="emailLocal"`,
		`value="smoke-orders-viewer"`,
		"@smoke.acme.test",
		"Suggested naming:",
		"usr-form-client-id-field",
		"domain locked to @smoke.acme.test",
		`"usrSynthetic":true`,
		`"usrCreateReady":true`,
	)
	mustNotContain(t, toggleBody, "usr-form-link-field")

	// 2b. Toggling synthetic back OFF disables Create User again until an email check passes.
	toggleOffBody := usrBody(t, h.do(t, anchorAdmin(), req{
		target:   "/ui/users/synthetic-toggle?name=Orders+Viewer",
		datastar: true,
	}))
	mustContain(t, toggleOffBody, `"usrSynthetic":false`, `"usrCreateReady":false`)

	// 3. Submitting with synthetic=1 enforces @smoke.acme.test server-side even if a
	//    caller also sends a tampered email field, and renders the one-time password dialog.
	form := url.Values{
		"synthetic":  {"1"},
		"name":       {"Orders Viewer"},
		"emailLocal": {"smoke-orders-viewer"},
		"email":      {"evil@attacker.example"},
		"clientId":   {"clt_acme"},
	}
	rec := h.do(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/users/new", datastar: true, multipart: true, form: form,
	})
	postBody := usrBody(t, rec)
	require.NotNil(t, h.users.createdDomain.Synthetic)
	assert.True(t, *h.users.createdDomain.Synthetic)
	assert.Equal(t, "smoke-orders-viewer@smoke.acme.test", h.users.createdDomain.Email)
	require.NotNil(t, h.users.createdDomain.Scope)
	assert.Equal(t, "CLIENT", *h.users.createdDomain.Scope)
	mustContain(t, postBody, "Generated password", "AbCdEfGhIjKlMnOpQrStUvWxYz012345")
	assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
}

func TestUserCreateSubmitGatedOnEmailCheck(t *testing.T) {
	h := newUsrHarness()

	// Valid new email enables Create User via signals without morphing the email input.
	okBody := usrBody(t, h.do(t, anchorAdmin(), req{
		target: "/ui/users/check-email?email=fresh@unmapped.test&name=Fresh", datastar: true,
	}))
	mustContain(t, okBody, `"usrCreateReady":true`, `"usrCheckedEmail":"fresh@unmapped.test"`)
	mustNotContain(t, okBody, `id="usr-form-email-field"`)

	// Existing email keeps Create User disabled.
	existsBody := usrBody(t, h.do(t, anchorAdmin(), req{
		target: "/ui/users/check-email?email=bob@acme.test&name=Bob", datastar: true,
	}))
	mustContain(t, existsBody, `"usrCreateReady":false`, `"usrCheckedEmail":"bob@acme.test"`)

	// Malformed email keeps Create User disabled and patches the field error.
	badBody := usrBody(t, h.do(t, anchorAdmin(), req{
		target: "/ui/users/check-email?email=not-an-email", datastar: true,
	}))
	mustContain(t, badBody, `"usrCreateReady":false`, `"usrCheckedEmail":""`, "Please enter a valid email address.")

	// Client admins do not run check-email, so their Create button starts enabled.
	caBody := usrBody(t, h.do(t, usrClientAdmin(usrPermView, usrPermCreate), req{
		target: "/ui/users/new", datastar: true,
	}))
	mustContain(t, caBody, `&#34;usrCreateReady&#34;:true`, `data-attr:disabled="$usrFormBusy"`)
	mustNotContain(t, caBody, "!$usrCreateReady")
}
