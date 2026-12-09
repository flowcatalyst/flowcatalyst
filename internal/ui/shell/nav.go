package shell

import (
	"slices"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/framework/go/ui/kit"
)

// The sidebar is two levels (the kit's app shell, app-shell.md "Navigation"):
// pages at the top level, and sections of pages. A section is an accordion
// entry on the full sidebar and one icon with a fly-out on the collapsed one,
// so every page is reachable in both. Entries keep the SPA's routes
// (frontend/src/config/navigation.ts) and its visibility rules
// (frontend/src/stores/permissions.ts: ROUTE_PERMISSIONS + canSeeScope); an
// entry not yet ported links to the SPA route, a ported one to its /ui page.
//
// Icons are Lucide names; every one must be in the kit sprite (assets_test.go
// checks every icon the UI names). A section's icon is the only thing the
// collapsed sidebar shows of it, so no two sections share one.

type navEntry struct {
	label string
	icon  string
	// spa is the SPA route; ui the ported /ui route ("" = not ported).
	spa, ui string
	// permission required to see the entry ("" = none), as ROUTE_PERMISSIONS.
	permission string
	// scope restricts the entry to anchor or client users ("" = everyone).
	scope string
	// feature is the platform feature the entry needs ("" = none).
	feature string
}

// navSection is a run of the sidebar: with a label a section, without one
// pages at the top level.
type navSection struct {
	label, icon string
	entries     []navEntry
}

const (
	scopeAnchor = "anchor"
	scopeClient = "client"
)

const featureIngestion = "ingestion"

// pushViewPerms: the Push pages need the view permission, which the manage permission implies
// ("|" separates alternatives; any one shows the entry).
const pushViewPerms = "platform:admin:push:view|platform:admin:push:manage"

// usageViewPerms: the Usage pages need the view permission, which manage and adjust imply.
const usageViewPerms = "platform:admin:usage:view|platform:admin:usage:manage|platform:admin:usage:adjust"

// mailViewPerms: the Mail pages need the view permission, which the manage permission implies.
const mailViewPerms = "platform:admin:mail:view|platform:admin:mail:manage"

// flagsViewPerms: the Feature Flags pages need view or manage permission.
const flagsViewPerms = "platform:admin:flags:view|platform:admin:flags:manage"

// Features are the platform features that switch navigation entries on (the
// public platform config's features: GET /api/config/platform).
type Features struct {
	// Ingestion shows the ingestion pages (FC_INGESTION_ENABLED).
	Ingestion bool
}

func (f Features) has(feature string) bool {
	switch feature {
	case "":
		return true
	case featureIngestion:
		return f.Ingestion
	}
	return false
}

var navigation = []navSection{
	{entries: []navEntry{
		{label: "Dashboard", icon: "house", spa: "/dashboard", ui: "/ui/dashboard", permission: "platform:*:*:*", scope: scopeAnchor},
	}},
	{label: "Identity & Access", icon: "users", entries: []navEntry{
		{label: "Users", icon: "users", spa: "/users", ui: "/ui/users", permission: "platform:iam:user:view", scope: scopeAnchor},
		{label: "Service Accounts", icon: "server", spa: "/identity/service-accounts", ui: "/ui/service-accounts", permission: "platform:iam:service-account:view"},
		{label: "Developer Users", icon: "code", spa: "/identity/developer-users", ui: "/ui/developer-users", scope: scopeAnchor},
		{label: "Identity Providers", icon: "id-card", spa: "/authentication/identity-providers", ui: "/ui/identity-providers", permission: "platform:iam:identity-provider:view"},
		{label: "Email Domains", icon: "mail", spa: "/authentication/email-domain-mappings", ui: "/ui/email-domains", permission: "platform:iam:email-domain-mapping:view"},
		{label: "OAuth Clients", icon: "key-round", spa: "/authentication/oauth-clients", ui: "/ui/oauth-clients", permission: "platform:auth:oauth-client:view"},
		{label: "Field Workers", icon: "user", ui: "/ui/field-workers", permission: "platform:iam:field-worker:view"},
		{label: "Field Devices", icon: "monitor", ui: "/ui/field-devices", permission: "platform:iam:field-device:view"},
		{label: "Field Policy", icon: "shield-check", ui: "/ui/field-policy", permission: "platform:iam:field-device:view"},
		{label: "Roles", icon: "shield", spa: "/authorization/roles", ui: "/ui/roles", permission: "platform:iam:role:view", scope: scopeAnchor},
		{label: "Permissions", icon: "lock", spa: "/authorization/permissions", ui: "/ui/permissions", permission: "platform:iam:permission:view", scope: scopeAnchor},
	}},
	{label: "Client Administration", icon: "building-2", entries: []navEntry{
		{label: "User Management", icon: "users", spa: "/client-administration/users", ui: "/ui/users", permission: "platform:iam:user:view", scope: scopeClient},
		{label: "Reset Approvals", icon: "shield", spa: "/authentication/reset-approvals", ui: "/ui/reset-approvals", permission: "platform:iam:user:update"},
	}},
	{label: "Portal", icon: "globe", entries: []navEntry{
		{label: "Portal Apps", icon: "app-window", spa: "/identity/portal-apps", ui: "/ui/portal-apps", permission: "platform:iam:portal-user:view"},
		{label: "Portal Users", icon: "globe", spa: "/identity/portal-users", ui: "/ui/portal-users", permission: "platform:iam:portal-user:view"},
	}},
	{label: "Platform", icon: "layout-grid", entries: []navEntry{
		{label: "Applications", icon: "layout-grid", spa: "/applications", ui: "/ui/applications", permission: "platform:admin:application:view"},
		{label: "Clients", icon: "building-2", spa: "/clients", ui: "/ui/clients", permission: "platform:admin:client:view"},
		{label: "Feature Flags", icon: "workflow", ui: "/ui/flags", permission: flagsViewPerms, scope: scopeAnchor},
		{label: "Ingestions", icon: "download", ui: "/ui/ingestions", permission: "platform:ingestion:ingestion:view", feature: featureIngestion},
		{label: "Ingestion sets", icon: "archive", ui: "/ui/ingestion-sets", permission: "platform:ingestion:ingestion:view", scope: scopeAnchor, feature: featureIngestion},
		{label: "CORS Origins", icon: "link", spa: "/platform/cors", ui: "/ui/cors-origins", permission: "platform:admin:cors:view"},
		{label: "Audit Log", icon: "history", spa: "/platform/audit-log", ui: "/ui/audit-log", permission: "platform:admin:audit:view"},
		{label: "Documentation", icon: "book-open", spa: "/platform/docs", ui: "/ui/platform/docs", scope: scopeAnchor},
		{label: "Login Attempts", icon: "log-in", spa: "/platform/login-attempts", ui: "/ui/login-attempts", permission: "platform:admin:login-attempt:view"},
		{label: "Partitions", icon: "database", ui: "/ui/partitions", scope: scopeAnchor},
	}},
	{label: "Messaging", icon: "inbox", entries: []navEntry{
		{label: "Events", icon: "inbox", spa: "/events", ui: "/ui/events", permission: "platform:messaging:event:view"},
		{label: "Event Types", icon: "zap", spa: "/event-types", ui: "/ui/event-types", permission: "platform:messaging:event-type:view"},
		{label: "Subscriptions", icon: "bell", spa: "/subscriptions", ui: "/ui/subscriptions", permission: "platform:messaging:subscription:view"},
		{label: "Connections", icon: "link", spa: "/connections", ui: "/ui/connections", permission: "platform:messaging:connection:view"},
		{label: "Dispatch Pools", icon: "database", spa: "/dispatch-pools", ui: "/ui/dispatch-pools", permission: "platform:messaging:dispatch-pool:view"},
		{label: "Functions", icon: "box", spa: "/functions", ui: "/ui/functions", permission: "platform:function:function:view"},
		{label: "Dispatch Jobs", icon: "send", spa: "/dispatch-jobs", ui: "/ui/dispatch-jobs", permission: "platform:messaging:dispatch-job:view"},
		{label: "Job Descriptors", icon: "tag", ui: "/ui/dispatch-job-descriptors", permission: "platform:messaging:dispatch-job-descriptor:view"},
		{label: "Scheduled Jobs", icon: "clock", spa: "/scheduled-jobs", ui: "/ui/scheduled-jobs", permission: "platform:messaging:scheduled-job:view"},
	}},
	{label: "Push", icon: "zap", entries: []navEntry{
		{label: "Applications", icon: "layout-grid", ui: "/ui/push/applications", permission: pushViewPerms, scope: scopeAnchor},
		{label: "Live", icon: "zap", ui: "/ui/push/live", permission: pushViewPerms, scope: scopeAnchor},
		{label: "Recent pushes", icon: "history", ui: "/ui/push/recent", permission: pushViewPerms, scope: scopeAnchor},
		{label: "Test send", icon: "send", ui: "/ui/push/test", permission: "platform:admin:push:manage", scope: scopeAnchor},
	}},
	{label: "Mail", icon: "mail", entries: []navEntry{
		{label: "Deliveries", icon: "send", ui: "/ui/mail/deliveries", permission: mailViewPerms, scope: scopeAnchor},
		{label: "Types", icon: "tag", ui: "/ui/mail/types", permission: mailViewPerms, scope: scopeAnchor},
		{label: "Limits", icon: "shield-check", ui: "/ui/mail/limits", permission: mailViewPerms, scope: scopeAnchor},
		{label: "Pauses", icon: "pause", ui: "/ui/mail/pauses", permission: mailViewPerms, scope: scopeAnchor},
		{label: "Senders and domains", icon: "mail", ui: "/ui/mail/senders", permission: mailViewPerms, scope: scopeAnchor},
		{label: "Suppressions", icon: "ban", ui: "/ui/mail/suppressions", permission: mailViewPerms, scope: scopeAnchor},
	}},
	{label: "Usage", icon: "database", entries: []navEntry{
		{label: "Statements", icon: "list", ui: "/ui/usage/statements", permission: usageViewPerms, scope: scopeAnchor},
		{label: "Quotas", icon: "shield-check", ui: "/ui/usage/quotas", permission: usageViewPerms, scope: scopeAnchor},
	}},
	{label: "Developer", icon: "code", entries: []navEntry{
		{label: "Applications", icon: "book-open", spa: "/developer", ui: "/ui/developer", permission: "platform:developer:application-openapi:view"},
		{label: "Processes", icon: "network", spa: "/processes", ui: "/ui/processes", permission: "platform:messaging:process:view"},
	}},
	{label: "Settings", icon: "settings", entries: []navEntry{
		{label: "Theme", icon: "palette", spa: "/platform/settings/theme", ui: "/ui/platform/settings/theme", permission: "platform:admin:settings:view"},
		{label: "Names", icon: "tag", spa: "/platform/settings/names", ui: "/ui/platform/settings/names", permission: "platform:admin:settings:view"},
		{label: "Configuration", icon: "list", spa: "/platform/settings/config", ui: "/ui/platform/config", permission: "platform:admin:config:view"},
	}},
	{label: "Debug", icon: "wrench", entries: []navEntry{
		{label: "Raw Events", icon: "database", spa: "/platform/debug/events", ui: "/ui/debug/events", permission: "platform:messaging:event:view-raw"},
		{label: "Raw Dispatch Jobs", icon: "database", spa: "/platform/debug/dispatch-jobs", ui: "/ui/debug/dispatch-jobs", permission: "platform:messaging:dispatch-job:view-raw"},
	}},
}

// visible applies the SPA's rules: a role-less user sees nothing (the guard
// refuses them before this runs); the scope must match (anchor users have no
// home client: the AuthContext's anchor scope); the permission, if any, must
// be held (wildcards as the backend matches them).
func (e navEntry) visible(ac *auth.AuthContext, features Features) bool {
	if !features.has(e.feature) {
		return false
	}
	switch e.scope {
	case scopeAnchor:
		if !ac.IsAnchor() {
			return false
		}
	case scopeClient:
		if ac.IsAnchor() {
			return false
		}
	}
	if e.permission == "" {
		return true
	}
	return slices.ContainsFunc(strings.Split(e.permission, "|"), ac.HasPermission)
}

func (e navEntry) href() string {
	if e.ui != "" {
		return e.ui
	}
	return e.spa
}

// isCurrent marks the entry for the page at path (the /ui path being rendered).
func (e navEntry) isCurrent(path string) bool {
	return e.ui != "" && (path == e.ui || strings.HasPrefix(path, e.ui+"/"))
}

// Navigation is the sidebar for ac, with the entry for currentPath marked
// current. Empty groups are dropped, as the SPA does.
func Navigation(ac *auth.AuthContext, currentPath string) []kit.NavGroup {
	return NavigationWith(ac, currentPath, Features{})
}

// NavigationWith is Navigation with the platform features that are on: an
// entry that needs a feature is absent without it. A section with no entry the
// caller may see is dropped.
func NavigationWith(ac *auth.AuthContext, currentPath string, features Features) []kit.NavGroup {
	var out []kit.NavGroup
	for _, sec := range navigation {
		var items []kit.NavItem
		for _, e := range sec.entries {
			if e.visible(ac, features) {
				items = append(items, kit.NavItem{Label: e.label, Href: e.href(), Icon: e.icon, Current: e.isCurrent(currentPath)})
			}
		}
		if len(items) > 0 {
			out = append(out, kit.NavGroup{Label: sec.label, Icon: sec.icon, Items: items})
		}
	}
	return out
}

// The pages /ui/ prefers to open, in order: the dashboard, then the page /ui/
// opened before there was a dashboard.
const (
	landingDashboard = "/ui/dashboard"
	landingPools     = "/ui/dispatch-pools"
)

// Landing is the page /ui/ opens for the caller: the Dashboard when the
// sidebar shows it, else Dispatch Pools when it shows that, else the first /ui
// page the sidebar shows them (a client administrator lands on User
// Management), else their profile. It never picks an entry that still links to
// the SPA, and never a page the caller's sidebar does not offer, so nobody
// lands on a page they may not open.
func (s *Shell) Landing(ac *auth.AuthContext) string {
	return landing(NavigationWith(ac, "", s.Features))
}

func landing(groups []kit.NavGroup) string {
	first, pools := "", false
	for _, g := range groups {
		for _, it := range g.Items {
			if !strings.HasPrefix(it.Href, "/ui/") {
				continue
			}
			switch it.Href {
			case landingDashboard:
				return landingDashboard
			case landingPools:
				pools = true
			}
			if first == "" {
				first = it.Href
			}
		}
	}
	if pools {
		return landingPools
	}
	if first != "" {
		return first
	}
	return "/ui/profile"
}
