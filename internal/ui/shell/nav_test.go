package shell

import (
	"slices"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/framework/go/ui/kit"
)

func labels(groups []kit.NavGroup) []string {
	var out []string
	for _, g := range groups {
		for _, it := range g.Items {
			out = append(out, g.Label+"/"+it.Label)
		}
	}
	return out
}

func TestNavigationVisibility(t *testing.T) {
	admin := &auth.AuthContext{Scope: auth.ScopeAnchor, Roles: []string{"platform:super-admin"}, Permissions: []string{"platform:*:*:*"}}
	adminNav := labels(Navigation(admin, "/ui/dispatch-pools"))
	for _, want := range []string{"/Dashboard", "Identity & Access/Users", "Identity & Access/Roles", "Settings/Theme", "Mail/Deliveries", "Messaging/Dispatch Pools"} {
		if !slices.Contains(adminNav, want) {
			t.Errorf("admin nav lacks %s", want)
		}
	}
	if slices.Contains(adminNav, "Client Administration/User Management") {
		t.Error("client-scoped entry shown to an anchor user")
	}

	clientAdmin := &auth.AuthContext{
		Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"platform:client-admin"},
		Permissions: []string{"platform:iam:user:view", "platform:iam:user:update", "platform:messaging:dispatch-pool:view"},
	}
	clientNav := labels(Navigation(clientAdmin, ""))
	want := []string{"Client Administration/User Management", "Client Administration/Reset Approvals", "Messaging/Dispatch Pools"}
	if !slices.Equal(clientNav, want) {
		t.Errorf("client admin nav = %v, want %v", clientNav, want)
	}
}

func TestNavigationLinksAndCurrent(t *testing.T) {
	admin := &auth.AuthContext{Scope: auth.ScopeAnchor, Permissions: []string{"platform:*:*:*"}, Roles: []string{"r"}}
	var pools, conns, subs kit.NavItem
	for _, g := range Navigation(admin, "/ui/dispatch-pools") {
		for _, it := range g.Items {
			switch it.Label {
			case "Dispatch Pools":
				pools = it
			case "Connections":
				conns = it
			case "Dashboard":
				subs = it
			}
			if it.Current && it.Label != "Dispatch Pools" {
				t.Errorf("%s marked current", it.Label)
			}
		}
	}
	if pools.Href != "/ui/dispatch-pools" || !pools.Current {
		t.Errorf("ported entry: %+v", pools)
	}
	if conns.Href != "/ui/connections" || conns.Current {
		t.Errorf("ported entry, not current: %+v", conns)
	}
	if subs.Href != "/ui/dashboard" || subs.Current {
		t.Errorf("ported entry, not current: %+v", subs)
	}
}

func TestInitials(t *testing.T) {
	for in, want := range map[string]string{"Ada Lovelace": "AL", "admin@flowcatalyst.local": "A", "grace.hopper@example.com": "GH", "": "", "x": "X"} {
		if got := initials(in); got != want {
			t.Errorf("initials(%q) = %q, want %q", in, got, want)
		}
	}
}

// The sidebar is two levels: the dashboard at the top level, everything else in
// a section with its own icon and a key that is unique (the kit's ids, signal
// and cookie use it). The collapsed sidebar shows a section as its icon alone,
// so no two sections share one.
func TestSections(t *testing.T) {
	admin := &auth.AuthContext{Scope: auth.ScopeAnchor, Permissions: []string{"platform:*:*:*"}, Roles: []string{"r"}}
	nav := NavigationWith(admin, "", Features{Ingestion: true})
	if len(nav) == 0 || nav[0].Label != "" || len(nav[0].Items) != 1 || nav[0].Items[0].Label != "Dashboard" {
		t.Fatalf("the first group should be the dashboard at the top level: %+v", nav[0])
	}
	keys, icons := map[string]string{}, map[string]string{}
	var order []string
	for _, g := range nav[1:] {
		if g.Label == "" {
			t.Errorf("a second group of top-level pages: %+v", g.Items)
			continue
		}
		order = append(order, g.Label)
		key := kit.NavKey(g)
		if other, dup := keys[key]; key == "" || dup {
			t.Errorf("section %q has an empty or duplicate key %q (%q)", g.Label, key, other)
		}
		keys[key] = g.Label
		if other, dup := icons[g.Icon]; g.Icon == "" || dup {
			t.Errorf("section %q has no icon of its own: %q (%q)", g.Label, g.Icon, other)
		}
		icons[g.Icon] = g.Label
	}
	want := []string{"Identity & Access", "Client Administration", "Portal", "Platform", "Messaging", "Push", "Mail", "Usage", "Developer", "Settings", "Debug"}
	if !slices.Equal(order, want) {
		t.Errorf("sections = %v, want %v", order, want)
	}
	if kit.NavKey(kit.NavGroup{Label: "Identity & Access"}) != "identity-access" {
		t.Error("the section key is the label's slug")
	}
}

// The section holding the current page is the one the kit opens on load,
// whatever the person left open before.
func TestCurrentPageOpensItsSection(t *testing.T) {
	admin := &auth.AuthContext{Scope: auth.ScopeAnchor, Permissions: []string{"platform:*:*:*"}, Roles: []string{"r"}}
	for path, section := range map[string]string{
		"/ui/mail/deliveries":          "mail",
		"/ui/push/applications":        "push",
		"/ui/applications":             "platform",
		"/ui/platform/settings/theme":  "settings",
		"/ui/platform/config":          "settings",
		"/ui/debug/events":             "debug",
		"/ui/events":                   "messaging",
		"/ui/usage/quotas":             "usage",
		"/ui/developer":                "developer",
		"/ui/dispatch-pools/dpl_1":     "messaging",
		"/ui/platform/docs/some/page":  "platform",
		"/ui/dispatch-job-descriptors": "messaging",
	} {
		nav := Navigation(admin, path)
		if got := kit.NavInitialOpen(nav, "identity-access"); got != section {
			t.Errorf("%s opens %q, want %q", path, got, section)
		}
		current := 0
		for _, g := range nav {
			for _, it := range g.Items {
				if it.Current {
					current++
				}
			}
		}
		if current != 1 {
			t.Errorf("%s marks %d entries current, want 1", path, current)
		}
	}
	// The dashboard is in no section: the stored choice stands.
	if got := kit.NavInitialOpen(Navigation(admin, "/ui/dashboard"), "mail"); got != "mail" {
		t.Errorf("the dashboard opens %q, want the stored section", got)
	}
}

func TestLanding(t *testing.T) {
	sh := &Shell{}
	admin := &auth.AuthContext{Scope: auth.ScopeAnchor, Roles: []string{"platform:super-admin"}, Permissions: []string{"platform:*:*:*"}}
	if got := sh.Landing(admin); got != "/ui/dashboard" {
		t.Errorf("admin lands on %s, want /ui/dashboard", got)
	}
	// An anchor caller the dashboard is not offered to (no platform:*:*:*)
	// lands on Dispatch Pools, as before there was a dashboard.
	anchorOps := &auth.AuthContext{
		Scope: auth.ScopeAnchor, Roles: []string{"platform:ops"},
		Permissions: []string{"platform:messaging:dispatch-pool:view", "platform:iam:user:view"},
	}
	if got := sh.Landing(anchorOps); got != "/ui/dispatch-pools" {
		t.Errorf("anchor without the dashboard lands on %s, want /ui/dispatch-pools", got)
	}
	// A client-scoped caller never lands on the dashboard, even holding the
	// permission.
	clientAll := &auth.AuthContext{Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"x"}, Permissions: []string{"platform:*:*:*"}}
	if got := sh.Landing(clientAll); got == "/ui/dashboard" {
		t.Errorf("a client-scoped caller lands on the dashboard")
	}
	clientAdmin := &auth.AuthContext{
		Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"platform:client-admin"},
		Permissions: []string{"platform:iam:user:view", "platform:iam:user:update"},
	}
	if got := sh.Landing(clientAdmin); got != "/ui/users" {
		t.Errorf("client admin lands on %s, want /ui/users", got)
	}
	withPools := &auth.AuthContext{
		Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"platform:client-admin"},
		Permissions: []string{"platform:iam:user:view", "platform:messaging:dispatch-pool:view"},
	}
	if got := sh.Landing(withPools); got != "/ui/dispatch-pools" {
		t.Errorf("a caller who may see Dispatch Pools lands on %s", got)
	}
	nobody := &auth.AuthContext{Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"app:viewer"}}
	if got := sh.Landing(nobody); got != "/ui/profile" {
		t.Errorf("a caller with no console page lands on %s, want /ui/profile", got)
	}
	// An SPA-linked entry is never a landing.
	if got := landing([]kit.NavGroup{{Items: []kit.NavItem{{Href: "/dashboard"}, {Href: "/ui/roles"}}}}); got != "/ui/roles" {
		t.Errorf("landing = %s", got)
	}
	// The dashboard outranks Dispatch Pools wherever each sits in the sidebar.
	both := []kit.NavGroup{{Items: []kit.NavItem{{Href: "/ui/dispatch-pools"}}}, {Items: []kit.NavItem{{Href: "/ui/dashboard"}}}}
	if got := landing(both); got != "/ui/dashboard" {
		t.Errorf("landing = %s", got)
	}
}

// The Partitions entry follows the Platform section's Login Attempts entry, shows to anchor users
// whatever permissions they hold (the page has none of its own), and not to client-scoped users.
func TestPartitionsEntryIsAnchorOnly(t *testing.T) {
	anchorNoPerms := &auth.AuthContext{Scope: auth.ScopeAnchor, Roles: []string{"r"}}
	nav := labels(Navigation(anchorNoPerms, "/ui/partitions"))
	if !slices.Contains(nav, "Platform/Partitions") {
		t.Errorf("an anchor user's nav lacks Platform/Partitions: %v", nav)
	}
	admin := &auth.AuthContext{Scope: auth.ScopeAnchor, Permissions: []string{"platform:*:*:*"}, Roles: []string{"r"}}
	all := labels(Navigation(admin, ""))
	if i, j := slices.Index(all, "Platform/Login Attempts"), slices.Index(all, "Platform/Partitions"); i < 0 || j != i+1 {
		t.Errorf("Partitions should follow Login Attempts (at %d, %d): %v", i, j, all)
	}
	for _, g := range Navigation(anchorNoPerms, "/ui/partitions") {
		for _, it := range g.Items {
			if it.Label == "Partitions" && (it.Href != "/ui/partitions" || !it.Current) {
				t.Errorf("entry %+v", it)
			}
		}
	}

	client := &auth.AuthContext{
		Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"platform:client-admin"},
		Permissions: []string{"platform:*:*:*"},
	}
	if slices.Contains(labels(Navigation(client, "")), "Platform/Partitions") {
		t.Error("the Partitions entry is shown to a client-scoped user")
	}
}
