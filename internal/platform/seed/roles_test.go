package seed

import (
	"slices"
	"strings"
	"testing"
)

// TestPlatformPermissionsHaveFourSegments pins the permission shape every
// platform permission shares — platform:<subdomain>:<resource>:<action> —
// because wildcard matching is segment-wise with equal segment counts: a
// three-segment permission is one platform:*:*:* (super-admin) can never
// match. The function permissions were once three segments and super-admin
// could not so much as view a function.
func TestPlatformPermissionsHaveFourSegments(t *testing.T) {
	for _, r := range PlatformRoles() {
		for _, p := range r.Permissions {
			if n := len(strings.Split(p, ":")); n != 4 {
				t.Errorf("role %s: permission %q has %d segments, want 4", r.Name, p, n)
			}
		}
	}
}

// TestApplicationServiceRoleCarriesBatchIngestPermissions pins the owner
// ruling that each application delivers its own outbox with its own
// service-account credentials: the built-in application-service role holds
// the three batch-ingest permissions. Existing deployments get them from
// migration 069 (the seeder never rewrites an existing role).
func TestApplicationServiceRoleCarriesBatchIngestPermissions(t *testing.T) {
	want := []string{
		"platform:messaging:batch:events-write",
		"platform:messaging:batch:dispatch-jobs-write",
		"platform:admin:batch:audit-logs-write",
		// F19: an application syncs its own dispatch pools.
		"platform:messaging:dispatch-pool:sync",
	}
	for _, r := range PlatformRoles() {
		if r.Name != "platform:application-service" {
			continue
		}
		for _, p := range want {
			if !slices.Contains(r.Permissions, p) {
				t.Errorf("application-service role missing %q", p)
			}
		}
		return
	}
	t.Fatal("platform:application-service role not found")
}

// TestApplicationServiceRoleCarriesAdminPagePermissions pins F20: the built-in
// application-service role holds the permissions an application's own admin
// pages need, and no console (platform:iam / platform:messaging view)
// permission that would lift the application confinement. Existing
// deployments get them from migration 080.
func TestApplicationServiceRoleCarriesAdminPagePermissions(t *testing.T) {
	want := []string{
		"platform:application-service:event:view",
		"platform:application-service:dispatch-job:view",
		"platform:application-service:user:view",
		"platform:application-service:user:create",
		"platform:application-service:invitation:view",
		"platform:application-service:invitation:manage",
	}
	unconfining := []string{
		"platform:messaging:event:view", "platform:messaging:dispatch-job:view",
		"platform:iam:user:view", "platform:iam:user:create", "platform:*:*:*",
	}
	for _, r := range PlatformRoles() {
		if r.Name != "platform:application-service" {
			continue
		}
		for _, p := range want {
			if !slices.Contains(r.Permissions, p) {
				t.Errorf("application-service role missing %q", p)
			}
		}
		for _, p := range unconfining {
			if slices.Contains(r.Permissions, p) {
				t.Errorf("application-service role must not hold %q (it lifts the application confinement)", p)
			}
		}
		return
	}
	t.Fatal("platform:application-service role not found")
}

// TestFunctionDeployerRole pins F26: the CI deploy role holds exactly what
// `fcdev fn deploy --create --client <code>` needs, and nothing that widens it
// (no secret manage, no invoke, no domain/route manage, no wildcard).
func TestFunctionDeployerRole(t *testing.T) {
	want := []string{
		"platform:function:function:view",
		"platform:function:function:manage",
		"platform:function:version:publish",
		"platform:function:alias:promote",
		"platform:admin:client:view",
		"platform:admin:application:view",
	}
	for _, r := range PlatformRoles() {
		if r.Name != "platform:function-deployer" {
			continue
		}
		got := slices.Clone(r.Permissions)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("function-deployer permissions = %v, want %v", got, want)
		}
		if r.Description == nil || !strings.Contains(*r.Description, "DELETING") ||
			!strings.Contains(*r.Description, "function-publisher") {
			t.Errorf("description must state the delete caveat and point to function-publisher: %v", r.Description)
		}
		return
	}
	t.Fatal("platform:function-deployer role not found")
}

// The dispatch-job write actions are their own permissions (they were all
// dispatch-job:view). The built-in messaging-admin role holds the four ordinary
// ones; redrive-completed (re-delivering jobs that already succeeded) is held
// by no built-in role but super-admin's wildcard; the read-only viewer role
// holds none. Existing deployments get the grants from migration 085.
func TestDispatchJobWritePermissionsInBuiltInRoles(t *testing.T) {
	writes := []string{
		"platform:messaging:dispatch-job:requeue",
		"platform:messaging:dispatch-job:cancel",
		"platform:messaging:dispatch-job:complete",
		"platform:messaging:dispatch-job:edit-payload",
	}
	const redrive = "platform:messaging:dispatch-job:redrive-completed"
	seen := map[string]bool{}
	for _, r := range PlatformRoles() {
		seen[r.Name] = true
		if slices.Contains(r.Permissions, redrive) {
			t.Errorf("role %s holds %s; no built-in role should", r.Name, redrive)
		}
		switch r.Name {
		case "platform:messaging-admin":
			for _, p := range append([]string{"platform:messaging:dispatch-job:view"}, writes...) {
				if !slices.Contains(r.Permissions, p) {
					t.Errorf("messaging-admin missing %q", p)
				}
			}
		case "platform:viewer", "platform:admin-readonly", "platform:application-service":
			for _, p := range writes {
				if slices.Contains(r.Permissions, p) {
					t.Errorf("role %s must not hold %q", r.Name, p)
				}
			}
		}
	}
	if !seen["platform:messaging-admin"] {
		t.Fatal("messaging-admin role not found")
	}
}

// TestFunctionTracePermissionsInBuiltInRoles pins who holds the trace
// permissions (docs/function-trace-design.md section 1): operators switch
// tracing on and read bodies, readers read records with bodies withheld, the
// CI deployer role stays minimal, and the read-only platform:viewer reads no
// trace records. Existing deployments get the same from migrations 087 and 092.
func TestFunctionTracePermissionsInBuiltInRoles(t *testing.T) {
	want := map[string][]string{
		"platform:messaging-admin": {
			"platform:function:trace:view", "platform:function:trace:manage", "platform:function:trace:view-bodies",
			"platform:function:trace:indefinite",
		},
		"platform:viewer":              nil,
		"platform:function-publisher":  {"platform:function:trace:view"},
		"platform:function-deployer":   nil,
		"platform:admin":               nil,
		"platform:super-admin":         nil, // wildcard
		"platform:function-runner":     nil,
		"platform:application-service": nil,
	}
	got := map[string][]string{}
	for _, r := range PlatformRoles() {
		for _, p := range r.Permissions {
			if strings.HasPrefix(p, "platform:function:trace:") {
				got[r.Name] = append(got[r.Name], p)
			}
		}
	}
	for role, perms := range want {
		slices.Sort(perms)
		g := got[role]
		slices.Sort(g)
		if !slices.Equal(g, perms) {
			t.Errorf("%s holds trace permissions %v, want %v", role, g, perms)
		}
	}
}

// TestIngestionRoles pins who holds the ingestion permissions
// (docs/ingestion-design.md section 4): the admin holds every human grant,
// route included; route authoring is the pipeline's role of its own (with
// bind-secrets, so a pipeline can save a route); and only the runtime's role
// holds the runtime API.
func TestIngestionRoles(t *testing.T) {
	const (
		view     = "platform:ingestion:ingestion:view"
		create   = "platform:ingestion:ingestion:create"
		update   = "platform:ingestion:ingestion:update"
		del      = "platform:ingestion:ingestion:delete"
		promote  = "platform:ingestion:ingestion:promote"
		test     = "platform:ingestion:ingestion:test"
		route    = "platform:ingestion:ingestion:route"
		apply    = "platform:ingestion:set:apply"
		operate  = "platform:ingestion:runtime:operate"
		identity = "platform:ingestion:ingestion:runtime-identity"
		secrets  = "platform:ingestion:ingestion:bind-secrets"
		// The trace permissions (docs/ingestion-trace-design.md decision 8):
		// the administrator switches tracing on and reads bodies, the
		// operator reads records with bodies withheld, nobody else reads any.
		traceManage = "platform:ingestion:trace:manage"
		traceView   = "platform:ingestion:trace:view"
		traceBodies = "platform:ingestion:trace:view-bodies"
	)
	want := map[string][]string{
		"platform:ingestion-admin":        {view, create, update, del, promote, test, apply, route, identity, secrets, traceManage, traceView, traceBodies},
		"platform:ingestion-operator":     {view, update, test, traceView},
		"platform:ingestion-viewer":       {view},
		"platform:ingestion-route-author": {view, create, update, route, secrets},
		"platform:ingestion-runtime":      {operate},
	}
	got := map[string][]string{}
	for _, r := range PlatformRoles() {
		for _, p := range r.Permissions {
			if strings.HasPrefix(p, "platform:ingestion:") {
				got[r.Name] = append(got[r.Name], p)
			}
		}
	}
	for role, perms := range want {
		slices.Sort(perms)
		g := got[role]
		slices.Sort(g)
		if !slices.Equal(g, perms) {
			t.Errorf("%s holds %v, want %v", role, g, perms)
		}
		delete(got, role)
	}
	for role, perms := range got {
		t.Errorf("%s must not hold ingestion permissions, has %v", role, perms)
	}
}

// TestManageAccessPermissionInBuiltInRoles pins who may change a user's
// scope or client access (owner ruling 2026-10-25): the IAM administrator
// role holds platform:iam:user:manage-access, super-admin covers it with its
// wildcard, and the client administrator never holds it.
func TestManageAccessPermissionInBuiltInRoles(t *testing.T) {
	const perm = "platform:iam:user:manage-access"
	held := map[string]bool{}
	for _, r := range PlatformRoles() {
		held[r.Name] = slices.Contains(r.Permissions, perm)
		if r.Name == "platform:super-admin" && !slices.Contains(r.Permissions, permAdminAll) {
			t.Errorf("super-admin lost its wildcard, which covers %s", perm)
		}
	}
	if !held["platform:iam-admin"] {
		t.Errorf("platform:iam-admin must hold %s", perm)
	}
	if held["platform:client-admin"] {
		t.Errorf("platform:client-admin must never hold %s", perm)
	}
	for name, has := range held {
		if has && name != "platform:iam-admin" {
			t.Errorf("only platform:iam-admin holds %s explicitly; %s does too", perm, name)
		}
	}
}

// TestReset2FAPermissionInBuiltInRoles pins who may clear a user's 2FA
// (docs/auth-hardening-plan.md 8a): the IAM administrator and the client
// administrator hold platform:iam:user:reset-2fa (the client administrator only
// over their own clients, which the scope check confines); super-admin covers
// it with its wildcard; the read-only roles never hold it.
func TestReset2FAPermissionInBuiltInRoles(t *testing.T) {
	const perm = "platform:iam:user:reset-2fa"
	held := map[string]bool{}
	for _, r := range PlatformRoles() {
		held[r.Name] = slices.Contains(r.Permissions, perm)
	}
	for _, name := range []string{"platform:iam-admin", "platform:client-admin"} {
		if !held[name] {
			t.Errorf("%s must hold %s", name, perm)
		}
	}
	for _, name := range []string{"platform:iam-readonly", "platform:viewer", "platform:admin-readonly"} {
		if held[name] {
			t.Errorf("read-only role %s must not hold %s", name, perm)
		}
	}
}

// The field-policy lock is a platform administrator's authority
// (docs/field-policy-application-overrides.md section 3): platform:admin holds
// it (super-admin through its wildcard); no role an application's account or
// a client administrator is given does.
func TestFieldPolicyLockIsAPlatformAdministrators(t *testing.T) {
	holders := map[string]bool{}
	for _, r := range PlatformRoles() {
		if slices.Contains(r.Permissions, permFieldPolicyLock) {
			holders[r.Name] = true
		}
	}
	if !holders["platform:admin"] || len(holders) != 1 {
		t.Errorf("platform:iam:field-policy:lock is held by %v, want platform:admin only", holders)
	}
}

// Metering (docs/metering-spec.md section 7): the application-service role holds the four
// application grants and none of the operator permissions, which only super-admin lists.
func TestMeteringPermissions(t *testing.T) {
	app := []string{
		"platform:messaging:batch:usage-write",
		"platform:application-service:meters:sync",
		"platform:application-service:usage:check",
		"platform:application-service:usage:view",
	}
	operator := []string{"platform:admin:usage:view", "platform:admin:usage:manage", "platform:admin:usage:adjust"}
	found := 0
	for _, r := range PlatformRoles() {
		switch r.Name {
		case "platform:application-service":
			found++
			for _, p := range app {
				if !slices.Contains(r.Permissions, p) {
					t.Errorf("application-service role missing %q", p)
				}
			}
			for _, p := range operator {
				if slices.Contains(r.Permissions, p) {
					t.Errorf("application-service role must not hold the operator permission %q", p)
				}
			}
		case "platform:super-admin":
			found++
			for _, p := range operator {
				if !slices.Contains(r.Permissions, p) {
					t.Errorf("super-admin does not list %q (the catalogue would not have it)", p)
				}
			}
		}
	}
	if found != 2 {
		t.Fatal("application-service or super-admin role not found")
	}
}

// docs/client-lifecycle-spec.md decision D6: only super-admin holds the
// operator's offboarding permission (listed so it exists in the catalogue;
// platform:admin is not given it); the claim and the report are the
// application-service role's, and that role never holds the operator's.
func TestClientOffboardingPermissionsInBuiltInRoles(t *testing.T) {
	const claim = "platform:application-service:client-offboarding:claim"
	const report = "platform:application-service:client-offboarding:report"
	offboard, claims := map[string]bool{}, map[string]bool{}
	for _, r := range PlatformRoles() {
		if slices.Contains(r.Permissions, permAdminClientOffboard) {
			offboard[r.Name] = true
		}
		if slices.Contains(r.Permissions, claim) && slices.Contains(r.Permissions, report) {
			claims[r.Name] = true
		}
	}
	if !offboard["platform:super-admin"] || len(offboard) != 1 {
		t.Errorf("platform:admin:client:offboard is held by %v, want platform:super-admin only", offboard)
	}
	if !claims["platform:application-service"] || len(claims) != 1 {
		t.Errorf("the claim and the report are held by %v, want platform:application-service only", claims)
	}
}

// Mail (docs/mail-spec.md section 10): the application-service role holds the ingest and the
// mail-type sync and none of the operator permissions, which only super-admin lists.
func TestMailPermissions(t *testing.T) {
	app := []string{"platform:messaging:batch:mail-write", "platform:application-service:mail-types:sync"}
	operator := []string{"platform:admin:mail:view", "platform:admin:mail:manage"}
	found := 0
	for _, r := range PlatformRoles() {
		switch r.Name {
		case "platform:application-service":
			found++
			for _, p := range app {
				if !slices.Contains(r.Permissions, p) {
					t.Errorf("application-service role missing %q", p)
				}
			}
			for _, p := range operator {
				if slices.Contains(r.Permissions, p) {
					t.Errorf("application-service role must not hold the operator permission %q", p)
				}
			}
		case "platform:super-admin":
			found++
			for _, p := range operator {
				if !slices.Contains(r.Permissions, p) {
					t.Errorf("super-admin does not list %q (the catalogue would not have it)", p)
				}
			}
		}
	}
	if found != 2 {
		t.Fatal("application-service or super-admin role not found")
	}
}

// Protected resources (docs/mcp-auth-spec.md section 2): the application-service role declares
// its application's resources.
func TestResourcesSyncPermission(t *testing.T) {
	for _, r := range PlatformRoles() {
		if r.Name == "platform:application-service" {
			if !slices.Contains(r.Permissions, "platform:application-service:resources:sync") {
				t.Error("application-service role missing platform:application-service:resources:sync")
			}
			return
		}
	}
	t.Fatal("application-service role not found")
}

// Shared field-worker opt-in is platform-administrator only: held by
// platform:admin (and platform:super-admin via wildcard), never by client or
// field-administrator roles.
func TestFieldPolicySharedWorkersIsPlatformAdminOnly(t *testing.T) {
	holders := map[string]bool{}
	for _, r := range PlatformRoles() {
		if slices.Contains(r.Permissions, permFieldPolicySharedWorkers) {
			holders[r.Name] = true
		}
	}
	if !holders["platform:admin"] || len(holders) != 1 {
		t.Errorf("%s is held by %v, want platform:admin only", permFieldPolicySharedWorkers, holders)
	}
}
