package pages

import (
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestFieldPolicySharedWorkersWarningAndGating(t *testing.T) {
	f := fieldFixture()
	appID := string(f.apps[0].ID)

	// 1. Platform administrator sees the loud warning banner and enable form.
	anchor := fieldAnchor()
	body := fieldBody(t, f, anchor, req{target: "/ui/field-policy?client=clt_acme"})
	mustContain(t, body,
		"Shared device accounts (ill-advised)",
		"Ill-advised security exception — Decision Register &amp; audit trail required",
		"Decision Register",
		"audit trail",
		`action="/ui/field-policy/shared-workers/enable"`,
		`name="decisionRef"`,
		`name="acknowledged"`,
	)

	// 2. Client administrator (no platform:iam:field-policy:shared-workers) does NOT see the enable form
	// when no app is enabled, and a forged POST is refused.
	clientAdmin := fieldCaller([]string{"clt_acme"}, permFieldDeviceView, permFieldDeviceManage)
	bodyClient := fieldBody(t, f, clientAdmin, req{target: "/ui/field-policy?client=clt_acme"})
	mustNotContain(t, bodyClient, `action="/ui/field-policy/shared-workers/enable"`)

	rec := serveField(t, f, clientAdmin, nativePost("/ui/field-policy/shared-workers/enable",
		"client", "clt_acme", "application", appID, "decisionRef", "DEC-2026-001", "acknowledged", "1"))
	if rec.Code != 403 {
		t.Errorf("client admin enable status = %d, want 403", rec.Code)
	}
	if len(f.calls) != 0 {
		t.Errorf("client admin forged enable ran %v", f.calls)
	}

	// 3. Platform admin enabling succeeds and records the Decision Register ref.
	rec = serveField(t, f, anchor, postForm("/ui/field-policy/shared-workers/enable",
		"client", "clt_acme", "application", appID, "decisionRef", "DEC-2026-007", "reason", "Gate tablets", "acknowledged", "1"))
	mustContain(t, rec.Body.String(), "Shared device accounts enabled (audited)")
	mustContain(t, strings.Join(f.calls, "\n"), "enable-shared clt_acme "+appID+" ref=DEC-2026-007")

	// 4. Validation error when application is blank or backend refuses missing Decision Register ref.
	rec = serveField(t, f, anchor, postForm("/ui/field-policy/shared-workers/enable",
		"client", "clt_acme", "application", "", "decisionRef", "DEC-2026-007", "acknowledged", "1"))
	mustContain(t, rec.Body.String(), "The change was not saved: Choose an application.")

	f.failWith = usecase.Validation("POLICY_INVALID", "a Decision Register reference (decisionRef) is required")
	rec = serveField(t, f, anchor, postForm("/ui/field-policy/shared-workers/enable",
		"client", "clt_acme", "application", appID, "decisionRef", "", "acknowledged", "1"))
	mustContain(t, rec.Body.String(), "The change was not saved:")
	f.failWith = nil

	// 5. When enabled, both platform admin and client admin see the active exception + Decision Ref,
	// but only platform admin sees the Disable button.
	f.sharedApps = []fieldidentity.SharedWorkerApp{{
		ClientID:      "clt_acme",
		ApplicationID: appID,
		DecisionRef:   "DEC-2026-007",
		Reason:        "Gate tablets",
		EnabledBy:     "prn_admin",
		EnabledAt:     time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
	}}
	bodyClientActive := fieldBody(t, f, clientAdmin, req{target: "/ui/field-policy?client=clt_acme"})
	mustContain(t, bodyClientActive, "SHARED ACCOUNTS ACTIVE", "DEC-2026-007", "Gate tablets")
	mustNotContain(t, bodyClientActive, "Disable shared accounts", `action="/ui/field-policy/shared-workers/enable"`)

	bodyAdminActive := fieldBody(t, f, anchor, req{target: "/ui/field-policy?client=clt_acme"})
	mustContain(t, bodyAdminActive, "SHARED ACCOUNTS ACTIVE", "DEC-2026-007", "Disable shared accounts")

	// 6. Platform admin disabling calls DisableSharedWorkers.
	rec = serveField(t, f, anchor, postForm("/ui/field-policy/shared-workers/disable",
		"client", "clt_acme", "application", appID))
	mustContain(t, rec.Body.String(), "Shared device accounts disabled")
	mustContain(t, strings.Join(f.calls, "\n"), "disable-shared clt_acme "+appID)
}

func TestFieldWorkersShowsSharedBadgeAndDrawer(t *testing.T) {
	f := fieldFixture()
	appID := string(f.apps[0].ID)
	f.sharedApps = []fieldidentity.SharedWorkerApp{{
		ClientID: "clt_acme", ApplicationID: appID, DecisionRef: "DEC-2026-007",
		EnabledBy: "prn_admin", EnabledAt: time.Now().UTC(),
	}}
	hash := "hash"
	f.workers = append(f.workers, fieldidentity.Identity{
		ID: "fwk_shared1", ClientID: "clt_acme", WorkerCode: "YARD-POOL", Name: "Yard Shared Pool",
		Status: fieldidentity.StatusActive, PINHash: &hash, PINChangeRequired: false, IsShared: true,
		Apps: []fieldidentity.AppGrant{{AppID: appID, GrantedAt: time.Now().UTC()}},
	})

	manager := fieldCaller([]string{"clt_acme"}, permFieldWorkerView, permFieldWorkerManage)
	body := fieldBody(t, f, manager, req{target: "/ui/field-workers?client=clt_acme"})
	mustContain(t, body, "YARD-POOL", "SHARED", "Shared device account (ill-advised exception)")

	drawer := fieldBody(t, f, manager, req{target: "/ui/field-workers/fwk_shared1?client=clt_acme"})
	mustContain(t, drawer,
		"Shared device account (ill-advised)",
		"Set (fixed shared PIN; administrator-managed only)",
	)
	mustNotContain(t, drawer, "Linked platform user", "Biometric unlock keys")
}
