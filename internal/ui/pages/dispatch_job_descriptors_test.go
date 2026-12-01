package pages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	djdops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
)

type fakeDescStore struct {
	rows []dispatchjobdescriptor.DispatchJobDescriptor
}

func (f *fakeDescStore) FindAll(context.Context, *string) ([]dispatchjobdescriptor.DispatchJobDescriptor, error) {
	return append([]dispatchjobdescriptor.DispatchJobDescriptor(nil), f.rows...), nil
}

func (f *fakeDescStore) FindByID(_ context.Context, id string) (*dispatchjobdescriptor.DispatchJobDescriptor, error) {
	for i := range f.rows {
		if f.rows[i].ID == id {
			d := f.rows[i]
			return &d, nil
		}
	}
	return nil, nil
}

type fakeDescOps struct {
	created []djdops.CreateCommand
	updated []djdops.UpdateCommand
	deleted []string
	err     error
}

func (o *fakeDescOps) Create(_ context.Context, cmd djdops.CreateCommand) (string, error) {
	o.created = append(o.created, cmd)
	return "djd_9", o.err
}

func (o *fakeDescOps) Update(_ context.Context, cmd djdops.UpdateCommand) error {
	o.updated = append(o.updated, cmd)
	return o.err
}

func (o *fakeDescOps) Delete(_ context.Context, id string) error {
	o.deleted = append(o.deleted, id)
	return o.err
}

type fakeDescApps map[string]string // code → id

func (f fakeDescApps) FindByCode(_ context.Context, code string) (*application.Application, error) {
	if id, ok := f[code]; ok {
		return &application.Application{ID: ids.ApplicationID(id), Code: code}, nil
	}
	return nil, nil
}

func descRow(id, code, name string) dispatchjobdescriptor.DispatchJobDescriptor {
	day := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	app, _ := dispatchjobdescriptor.ParseCode(code)
	return dispatchjobdescriptor.DispatchJobDescriptor{ID: id, Code: code, ApplicationCode: app, Name: name, CreatedAt: day, UpdatedAt: day}
}

type descHarness struct {
	store *fakeDescStore
	ops   *fakeDescOps
}

func newDescHarness() *descHarness {
	return &descHarness{
		store: &fakeDescStore{rows: []dispatchjobdescriptor.DispatchJobDescriptor{
			descRow("djd_1", "orders:billing:invoice:export", "Export <invoice>"),
			descRow("djd_2", "crm:contacts:person:sync", "Sync person"),
		}},
		ops: &fakeDescOps{},
	}
}

func (h *descHarness) rec(t *testing.T, ac *auth.AuthContext, q req) *httptest.ResponseRecorder {
	t.Helper()
	return serveMounted(t, ac, q, &DispatchJobDescriptors{
		Store: h.store, Ops: h.ops, Apps: fakeDescApps{"orders": "app_orders", "crm": "app_crm"}, Shell: shellForTest(),
	})
}

const (
	djdViewPermTest   = "platform:messaging:dispatch-job-descriptor:view"
	djdCreatePermTest = "platform:messaging:dispatch-job-descriptor:create"
	djdUpdatePermTest = "platform:messaging:dispatch-job-descriptor:update"
	djdDeletePermTest = "platform:messaging:dispatch-job-descriptor:delete"
)

func TestDispatchJobDescriptorsList(t *testing.T) {
	h := newDescHarness()
	body := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-job-descriptors"}).Body.String()
	mustContain(t, body, "<title>Dispatch Job Descriptors · FlowCatalyst</title>", "Export &lt;invoice&gt;", "Sync person",
		`href="/ui/dispatch-job-descriptors/new"`, `href="/ui/dispatch-job-descriptors/djd_1/edit"`, `href="/ui/dispatch-job-descriptors/djd_1/delete"`,
		`href="/ui/dispatch-job-descriptors" class="fc-nav-item" title="Job Descriptors" aria-current="page"`)
	mustNotContain(t, body, "Export <invoice>")

	live := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-job-descriptors?q=crm", datastar: true}).Body.String()
	mustContain(t, live, "Sync person")
	mustNotContain(t, live, "Export &lt;invoice&gt;")

	// An application-scoped caller sees only its own applications'.
	svc := &auth.AuthContext{PrincipalID: "prn_svc", Scope: auth.ScopeAnchor, Applications: []string{"app_crm"}, Permissions: []string{djdViewPermTest}}
	own := h.rec(t, svc, req{target: "/ui/dispatch-job-descriptors"}).Body.String()
	mustContain(t, own, "Sync person")
	mustNotContain(t, own, "Export &lt;invoice&gt;")
	if rec := h.rec(t, svc, req{target: "/ui/dispatch-job-descriptors/djd_1/edit"}); rec.Code != http.StatusForbidden {
		t.Errorf("another application's descriptor: %d", rec.Code)
	}
}

func TestDispatchJobDescriptorsPermissions(t *testing.T) {
	h := newDescHarness()
	viewer := djdUser(djdViewPermTest)
	body := h.rec(t, viewer, req{target: "/ui/dispatch-job-descriptors"}).Body.String()
	mustContain(t, body, "Sync person")
	mustNotContain(t, body, "Add Descriptor", "/edit", "/delete")
	if rec := h.rec(t, djdUser(djdCreatePermTest), req{target: "/ui/dispatch-job-descriptors"}); rec.Code != http.StatusForbidden {
		t.Errorf("no view permission: %d", rec.Code)
	}
	for _, q := range []req{
		{target: "/ui/dispatch-job-descriptors/new"},
		{target: "/ui/dispatch-job-descriptors/djd_1/edit"},
		{target: "/ui/dispatch-job-descriptors/djd_1/delete"},
		{method: http.MethodPost, target: "/ui/dispatch-job-descriptors/new", form: url.Values{"code": {"a:b:c:d"}, "name": {"x"}}},
		{method: http.MethodPost, target: "/ui/dispatch-job-descriptors/djd_1/edit", form: url.Values{"name": {"x"}}},
		{method: http.MethodPost, target: "/ui/dispatch-job-descriptors/djd_1/delete"},
	} {
		if rec := h.rec(t, viewer, q); rec.Code != http.StatusForbidden {
			t.Errorf("view-only %s %s: %d", q.method, q.target, rec.Code)
		}
	}
	if n := len(h.ops.created) + len(h.ops.updated) + len(h.ops.deleted); n != 0 {
		t.Errorf("a refused request ran %d operations", n)
	}
	all := djdUser(djdViewPermTest, djdCreatePermTest, djdUpdatePermTest, djdDeletePermTest)
	mustContain(t, h.rec(t, all, req{target: "/ui/dispatch-job-descriptors"}).Body.String(), "Add Descriptor", "/djd_1/edit", "/djd_1/delete")
}

func TestDispatchJobDescriptorsWrites(t *testing.T) {
	h := newDescHarness()
	form := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-job-descriptors/new", datastar: true}).Body.String()
	mustContain(t, form, "Add Descriptor", `action="/ui/dispatch-job-descriptors/new"`, "application:subdomain:aggregate:action")

	// Create: the use case's field errors land on the field.
	h.ops.err = usecase.Validation("INVALID_CODE_FORMAT", "code must follow format: application:subdomain:aggregate:action")
	bad := h.rec(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-job-descriptors/new", datastar: true, multipart: true,
		form: url.Values{"code": {"a:b"}, "name": {"x"}},
	}).Body.String()
	mustContain(t, bad, `id="djd-add-code-err"`)
	h.ops.err = nil
	ok := h.rec(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-job-descriptors/new", datastar: true, multipart: true,
		form: url.Values{"code": {" orders:billing:invoice:void "}, "name": {" Void invoice "}, "description": {" "}},
	}).Body.String()
	mustContain(t, ok, "orders:billing:invoice:void", "added")
	if got := h.ops.created[len(h.ops.created)-1]; got.Code != "orders:billing:invoice:void" || got.Name != "Void invoice" || got.Description != nil {
		t.Errorf("create command %+v", got)
	}

	// Edit: the code is fixed; name and description are sent.
	edit := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-job-descriptors/djd_1/edit", datastar: true}).Body.String()
	mustContain(t, edit, "Edit Descriptor", "orders:billing:invoice:export", "disabled")
	h.rec(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-job-descriptors/djd_1/edit", datastar: true, multipart: true,
		form: url.Values{"name": {"Renamed"}, "description": {""}, "code": {"evil:x:y:z"}},
	})
	if len(h.ops.updated) != 1 || h.ops.updated[0].ID != "djd_1" || deref(h.ops.updated[0].Name) != "Renamed" || h.ops.updated[0].Description == nil {
		t.Errorf("update command %+v", h.ops.updated)
	}

	// Delete.
	confirm := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-job-descriptors/djd_1/delete", datastar: true}).Body.String()
	mustContain(t, confirm, "Delete Descriptor", "orders:billing:invoice:export")
	h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-job-descriptors/djd_1/delete", datastar: true})
	if len(h.ops.deleted) != 1 || h.ops.deleted[0] != "djd_1" {
		t.Errorf("deleted %v", h.ops.deleted)
	}
	if rec := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-job-descriptors/djd_404/delete"}); rec.Code != http.StatusNotFound {
		t.Errorf("missing descriptor: %d", rec.Code)
	}
}

// djdUser is a console user with these permissions, reaching every
// application (a user's default).
func djdUser(perms ...string) *auth.AuthContext {
	ac := connUser(perms...)
	ac.AllApplications = true
	return ac
}
