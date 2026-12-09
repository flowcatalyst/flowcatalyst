package pages

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
)

// The rule for list pages (docs/ui/README.md, "Page headers"): a page reached
// from a sidebar entry whose main content is a list has no visible title and
// no subtitle, only a hidden h1, and its buttons sit in the toolbar. This test
// walks the sidebar an administrator sees, so a page added to it later must be
// put in listPages or in headerPages, with a reason.

// listPages renders each list page, by its sidebar address, with an empty view.
var listPages = map[string]func() templ.Component{
	"/ui/users":                    func() templ.Component { return usrPage(usrView{Query: lq(usrList)}) },
	"/ui/service-accounts":         func() templ.Component { return saPage(saView{Query: lq(saList)}) },
	"/ui/developer-users":          func() templ.Component { return devUsersPage(devUsersView{Query: lq(devUserList)}) },
	"/ui/identity-providers":       func() templ.Component { return idpPage(idpView{Query: lq(idpList)}) },
	"/ui/email-domains":            func() templ.Component { return edmPage(edmView{Query: lq(edmList)}) },
	"/ui/oauth-clients":            func() templ.Component { return ocPage(ocView{Query: lq(ocList)}) },
	"/ui/field-workers":            func() templ.Component { return fieldWorkersPage(fieldWorkersView{Query: lq(fieldWorkerList)}) },
	"/ui/field-devices":            func() templ.Component { return fieldDevicesPage(fieldDevicesView{Query: lq(fieldDeviceList)}) },
	"/ui/roles":                    func() templ.Component { return rolesPage(rolesView{Query: lq(rolesList)}) },
	"/ui/permissions":              func() templ.Component { return permsPage(permsView{Query: lq(permsList)}) },
	"/ui/reset-approvals":          func() templ.Component { return raPage(raView{}) },
	"/ui/portal-apps":              func() templ.Component { return portalAppsPage(portalAppsView{}) },
	"/ui/portal-users":             func() templ.Component { return portalUsersPage(portalUsersView{Query: lq(portalUserList)}) },
	"/ui/applications":             func() templ.Component { return appsPage(appsView{Query: lq(appList)}) },
	"/ui/clients":                  func() templ.Component { return clientsPage(clientsView{Query: lq(clientList)}) },
	"/ui/flags":                    func() templ.Component { return flagsListPage(flagsListView{}) },
	"/ui/ingestions":               func() templ.Component { return ingsPage(ingsView{Query: parseIngsQuery(nil)}) },
	"/ui/ingestion-sets":           func() templ.Component { return ingSetsPage(ingSetsView{}) },
	"/ui/cors-origins":             func() templ.Component { return corsPage(corsView{Query: lq(corsList)}) },
	"/ui/audit-log":                func() templ.Component { return auditPage(auditView{}) },
	"/ui/login-attempts":           func() templ.Component { return loginPage(loginView{}) },
	"/ui/partitions":               func() templ.Component { return partitionsPage(partitionsView{}) },
	"/ui/push/applications":        func() templ.Component { return pushAppsPage(pushAppsView{}) },
	"/ui/push/recent":              func() templ.Component { return pushRecentPage(pushRecentView{}) },
	"/ui/usage/statements":         func() templ.Component { return usageStatementsPage(usageStatementsView{}) },
	"/ui/usage/quotas":             func() templ.Component { return usageQuotasPage(usageQuotasView{}) },
	"/ui/mail/deliveries":          func() templ.Component { return mailPage(mailView{Section: "deliveries"}) },
	"/ui/mail/types":               func() templ.Component { return mailPage(mailView{Section: "types"}) },
	"/ui/mail/limits":              func() templ.Component { return mailPage(mailView{Section: "limits"}) },
	"/ui/mail/pauses":              func() templ.Component { return mailPage(mailView{Section: "pauses"}) },
	"/ui/mail/senders":             func() templ.Component { return mailPage(mailView{Section: "senders"}) },
	"/ui/mail/suppressions":        func() templ.Component { return mailPage(mailView{Section: "suppressions"}) },
	"/ui/platform/config":          func() templ.Component { return cfgPage(cfgView{Query: lq(cfgList)}) },
	"/ui/debug/events":             func() templ.Component { return dbgEvPage(dbgEvView{}) },
	"/ui/debug/dispatch-jobs":      func() templ.Component { return dbgDjPage(dbgDjView{}) },
	"/ui/events":                   func() templ.Component { return evPage(evView{Query: parseEvQuery(nil)}) },
	"/ui/event-types":              func() templ.Component { return etPage(etView{Query: lq(etList)}) },
	"/ui/subscriptions":            func() templ.Component { return subsPage(subsView{Query: lq(subList)}) },
	"/ui/connections":              func() templ.Component { return connsPage(connsView{Query: lq(connList)}) },
	"/ui/dispatch-pools":           func() templ.Component { return poolsPage(poolsView{Query: lq(poolList)}) },
	"/ui/functions":                func() templ.Component { return fnsPage(fnsView{Query: lq(fnsList)}) },
	"/ui/dispatch-jobs":            func() templ.Component { return djPage(djView{Query: parseDJQuery(nil)}) },
	"/ui/dispatch-job-descriptors": func() templ.Component { return djdPage(djdView{Query: lq(djdList)}) },
	"/ui/scheduled-jobs":           func() templ.Component { return sjPage(sjView{Query: lq(sjList)}) },
	"/ui/developer":                func() templ.Component { return devListPage(nil) },
	"/ui/processes":                func() templ.Component { return procsPage(procsView{Query: lq(procList)}) },
}

// headerPages are the sidebar pages that are not lists and keep their header.
var headerPages = map[string]string{
	"/ui/dashboard":               "the dashboard",
	"/ui/field-policy":            "a settings form for one client, not a list",
	"/ui/platform/docs":           "documentation pages",
	"/ui/push/live":               "live counters in cards, not a list",
	"/ui/push/test":               "a form",
	"/ui/platform/settings/theme": "a settings page",
	"/ui/platform/settings/names": "a settings page",
}

func navPaths(t *testing.T) []string {
	t.Helper()
	ac := &auth.AuthContext{
		PrincipalID: "prn_1", Scope: auth.ScopeAnchor, PrincipalType: auth.PrincipalTypeUser,
		Roles: []string{"platform:super-admin"}, Permissions: []string{"platform:*:*:*"},
	}
	var out []string
	for _, g := range shell.NavigationWith(ac, "", shell.Features{Ingestion: true}) {
		for _, it := range g.Items {
			if it.Href != "" {
				out = append(out, it.Href)
			}
		}
	}
	return out
}

func TestListPagesHaveOnlyAHiddenHeading(t *testing.T) {
	paths := navPaths(t)
	if len(paths) < 40 {
		t.Fatalf("the sidebar offers %d pages: %v", len(paths), paths)
	}
	offered := map[string]bool{}
	for _, p := range paths {
		offered[p] = true
		if !strings.HasPrefix(p, "/ui/") {
			continue // an entry that still links to the SPA
		}
		build, isList := listPages[p]
		_, isHeader := headerPages[p]
		switch {
		case isList && isHeader:
			t.Errorf("%s is in both listPages and headerPages", p)
		case !isList && !isHeader:
			t.Errorf("%s is a sidebar page that is in neither listPages nor headerPages", p)
		case isList:
			var b strings.Builder
			if err := renderSafely(build(), &b); err != nil {
				t.Errorf("%s: %v", p, err)
				continue
			}
			body := b.String()
			if n := strings.Count(body, "<h1"); n != 1 {
				t.Errorf("%s has %d h1, want exactly one", p, n)
			}
			if !strings.Contains(body, `<h1 class="sr-only">`) {
				t.Errorf("%s: its h1 is not the hidden list heading", p)
			}
			for _, bad := range []string{"fc-page-header", "fc-page-title", "fc-page-subtitle"} {
				if strings.Contains(body, bad) {
					t.Errorf("%s is a list page and shows a page header (%s): use listHeading and the toolbar's Actions", p, bad)
				}
			}
		}
	}
	for p := range listPages {
		if !offered[p] {
			t.Errorf("listPages names %s, which the administrator's sidebar does not offer", p)
		}
	}
}

// Header buttons are in the toolbar, beside its form, not inside it.
func TestListToolbarCarriesTheActions(t *testing.T) {
	var b strings.Builder
	v := rolesView{Query: lq(rolesList), Perms: rolesPerms{Create: true}}
	if err := rolesPage(v).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	body := b.String()
	row := strings.Index(body, `class="fc-toolbar-row"`)
	form := strings.Index(body, `class="fc-table-toolbar"`)
	acts := strings.Index(body, `class="fc-toolbar-actions"`)
	if row < 0 || form < row || acts < form {
		t.Fatalf("toolbar row, form, actions out of order (%d %d %d)", row, form, acts)
	}
	if !strings.Contains(body[acts:], `id="role-actions"`) || !strings.Contains(body[acts:], "Create Role") {
		t.Error("the Create Role button is not in the toolbar's actions")
	}
}

// lq is the query of a list opened without parameters.
func lq(spec *listSpec) listQuery { return parseListQuery(nil, spec) }

// renderSafely turns a panic into an error, so the failure names the page.
func renderSafely(c templ.Component, b *strings.Builder) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("render panicked: %v", r)
		}
	}()
	return c.Render(context.Background(), b)
}
