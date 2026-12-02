package pages

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The expression is one comma expression (Datastar splits a script on
// semicolons), guards the addresses it may replace, and names the signals and
// the list path it was built for.
func TestDrawerAddressExpr(t *testing.T) {
	expr := drawerAddressExpr("selDj", "selDj", "/ui/dispatch-jobs")
	mustContain(t, expr, `location.pathname === "/ui/dispatch-jobs"`, "$selDj ?", "encodeURIComponent($selDj)",
		// "/ui/dispatch-jobs/" is 18 characters: a further "/" means a deeper page.
		`location.pathname.indexOf('/', 18) < 0`, "history.replaceState(history.state, '', el.dataset.open)",
		`"/ui/dispatch-jobs" + (el.dataset.q || '')`)
	if strings.ContainsAny(expr, ";\n") {
		t.Errorf("the expression must be a single expression: %s", expr)
	}
	if open, closed := strings.Count(expr, "("), strings.Count(expr, ")"); open != closed {
		t.Errorf("unbalanced parentheses (%d, %d): %s", open, closed, expr)
	}
	byName := drawerAddressExpr("selRole", "selRoleName", "/ui/roles")
	mustContain(t, byName, "$selRole ?", "encodeURIComponent($selRoleName)")
	mustContain(t, drawerAddressAfterFetch("selDj", "selDj", "/ui/dispatch-jobs"), "evt.detail.type === 'finished' && setTimeout(() => (")
}

// A list page renders the address element beside its drawer, closed or open.
func TestDispatchJobsPageKeepsTheDrawerAddress(t *testing.T) {
	h := newDJHarness()
	for _, target := range []string{"/ui/dispatch-jobs", "/ui/dispatch-jobs/djb_1"} {
		body := h.do(t, anchorAdmin(), req{target: target})
		mustContain(t, body, "data-drawer-address", "data-on:datastar-fetch=", `location.pathname === &#34;/ui/dispatch-jobs&#34;`)
	}
	// A live fetch patches the drawer, not the page: the element is not sent again.
	mustNotContain(t, h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_1", datastar: true}), "data-drawer-address")
}

// Every page that mounts a record drawer also renders drawerAddress, so a new
// drawer page cannot ship without a shareable address by oversight.
func TestEveryDrawerPageKeepsTheAddress(t *testing.T) {
	files, err := filepath.Glob("*.templ")
	if err != nil {
		t.Fatal(err)
	}
	mount := regexp.MustCompile(`(?m)^\s*@\w+Drawer\(v\.Drawer\)\s*$`)
	checked := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !mount.Match(src) {
			continue
		}
		checked++
		if n := strings.Count(string(src), "@drawerAddress(") + strings.Count(string(src), "@drawerAddressBy("); n != 1 {
			t.Errorf("%s mounts a drawer and renders drawerAddress %d times (want once)", f, n)
		}
	}
	if checked < 24 {
		t.Errorf("only %d drawer pages found: the mount pattern no longer matches the templates", checked)
	}
}

// A role's address is /ui/roles/{name}, while its drawer's signal is the
// role's id: the page carries the name in a second signal, set with the first.
func TestRolesDrawerAddressIsTheRoleName(t *testing.T) {
	h := newRolesHarness()
	mustContain(t, h.do(t, rolesManager(), req{target: "/ui/roles"}), "selRoleName: &#39;&#39;", "encodeURIComponent($selRoleName)")
	mustContain(t, h.do(t, rolesManager(), req{target: "/ui/roles/orders%3Aadmin"}), `selRoleName: &#34;orders:admin&#34;`)
	live := h.do(t, rolesManager(), req{target: "/ui/roles/orders:admin", datastar: true})
	if !regexp.MustCompile(`"selRoleName":\s*"orders:admin"`).MatchString(live) {
		t.Errorf("the live drawer does not set the name signal:\n%s", live[max(0, len(live)-400):])
	}
}
