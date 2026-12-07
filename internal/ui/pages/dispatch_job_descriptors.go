package pages

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	djdops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// DescriptorStore is the slice of the dispatch job descriptor repository the
// page reads (GET /api/dispatch-job-descriptors).
type DescriptorStore interface {
	FindAll(ctx context.Context, application *string) ([]dispatchjobdescriptor.DispatchJobDescriptor, error)
	FindByID(ctx context.Context, id string) (*dispatchjobdescriptor.DispatchJobDescriptor, error)
}

// DescriptorCommands are the operations the page runs; DescriptorOps runs the
// API's use cases.
type DescriptorCommands interface {
	Create(ctx context.Context, cmd djdops.CreateCommand) (string, error)
	Update(ctx context.Context, cmd djdops.UpdateCommand) error
	Delete(ctx context.Context, id string) error
}

// DescriptorOps runs the descriptor use cases through the unit of work,
// exactly as internal/platform/dispatchjobdescriptor/api does.
type DescriptorOps struct {
	Repo *dispatchjobdescriptor.Repository
	Apps dispatchjobdescriptor.ApplicationLookup
	UoW  *usecasepgx.UnitOfWork
}

// Create runs CreateDispatchJobDescriptor and returns the new id.
func (o DescriptorOps) Create(ctx context.Context, cmd djdops.CreateCommand) (string, error) {
	ev, err := usecaseop.Run(ctx, o.UoW, djdops.CreateDispatchJobDescriptor(o.Repo, o.Apps), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return "", err
	}
	return ev.DescriptorID, nil
}

// Update runs UpdateDispatchJobDescriptor.
func (o DescriptorOps) Update(ctx context.Context, cmd djdops.UpdateCommand) error {
	_, err := usecaseop.Run(ctx, o.UoW, djdops.UpdateDispatchJobDescriptor(o.Repo, o.Apps), cmd, auth.NewExecutionContext(ctx))
	return err
}

// Delete runs DeleteDispatchJobDescriptor.
func (o DescriptorOps) Delete(ctx context.Context, id string) error {
	_, err := usecaseop.Run(ctx, o.UoW, djdops.DeleteDispatchJobDescriptor(o.Repo, o.Apps), djdops.DeleteCommand{ID: id}, auth.NewExecutionContext(ctx))
	return err
}

// DispatchJobDescriptors is the dispatch job descriptors page
// (/ui/dispatch-job-descriptors): the catalogue of display names the
// dispatch jobs pages show for jobs raised without a subscription, with
// search, sorting and paging, and add, edit and delete dialogs. The API's
// checks apply: dispatch-job-descriptor:view to read, :create, :update and
// :delete to change; an application-scoped caller sees and changes only its
// own applications' descriptors. The controls are hidden without the
// permission and a forged post is refused.
type DispatchJobDescriptors struct {
	Store DescriptorStore
	Ops   DescriptorCommands
	// Apps resolves a descriptor's application for an application-scoped
	// caller (nil refuses such a caller every descriptor).
	Apps  dispatchjobdescriptor.ApplicationLookup
	Shell *shell.Shell
}

const (
	djdPath   = "/ui/dispatch-job-descriptors"
	djdFormID = "djd-list"

	djdDialogSlot = "djd-dialog-slot"
	djdAddDialog  = "djd-add"
	djdEditDialog = "djd-edit"
	djdDelDialog  = "djd-delete"
	djdAddSignal  = "djdAdd"
	djdEditSignal = "djdEdit"

	djdLiveGet = "@get('/ui/dispatch-job-descriptors', {contentType: 'form'})"

	// djdAbout is the rule a person needs to use the page: when a name catalogued here is shown.
	djdAbout = "A job raised by a subscription shows the subscription's name; any other job shows the name catalogued here for its code."
)

var djdList = &listSpec{
	path:        djdPath,
	sortKeys:    []string{"code", "name", "application", "updated"},
	statusOK:    func(string) bool { return false },
	rows:        []int{10, 25, 50},
	defaultRows: 25,
}

var djdFieldCodes = map[string]string{
	"CODE_REQUIRED":       "code",
	"CODE_TOO_LONG":       "code",
	"INVALID_CODE_FORMAT": "code",
	"CODE_EXISTS":         "code",
	"NAME_REQUIRED":       "name",
	"NAME_TOO_LONG":       "name",
}

// Mount registers the page's routes (POSTs behind parseForm).
func (h *DispatchJobDescriptors) Mount(r chi.Router) {
	r.Get("/dispatch-job-descriptors", h.list)
	r.Get("/dispatch-job-descriptors/new", h.addForm)
	r.Get("/dispatch-job-descriptors/{id}/edit", h.editForm)
	r.Get("/dispatch-job-descriptors/{id}/delete", h.deleteForm)
	post := r.With(parseForm)
	post.Post("/dispatch-job-descriptors/new", h.add)
	post.Post("/dispatch-job-descriptors/{id}/edit", h.edit)
	post.Post("/dispatch-job-descriptors/{id}/delete", h.delete)
}

// ── list ───────────────────────────────────────────────────────────────

type djdPerms struct{ Create, Update, Delete bool }

func djdPermsFor(ac *auth.AuthContext) djdPerms {
	return djdPerms{
		Create: auth.CanCreateDispatchJobDescriptors(ac) == nil,
		Update: auth.CanUpdateDispatchJobDescriptors(ac) == nil,
		Delete: auth.CanDeleteDispatchJobDescriptors(ac) == nil,
	}
}

type djdRow struct {
	ID, Code, Application, Name, Description string
	Updated                                  time.Time
	EditHref, DeleteHref                     string
}

type djdView struct {
	Query       listQuery
	Rows        []djdRow
	Total       int
	Page, Pages int
	Perms       djdPerms
	Dialog      templ.Component
}

func (h *DispatchJobDescriptors) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanReadDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view, err := h.listView(ctx, ac, parseListQuery(r.URL.Query(), djdList))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if ds.IsDatastar(r) {
		sse := ds.NewSSE(w, r)
		if err := errors.Join(view.patchTable(sse), sse.Patch(kit.TableToolbarState(view.toolbar().State())), sse.ReplaceURL(view.Query.URL())); err != nil {
			slog.DebugContext(ctx, "ui: descriptors patch not delivered", "err", err)
		}
		return
	}
	h.renderPage(w, r, http.StatusOK, view)
}

func (h *DispatchJobDescriptors) renderPage(w http.ResponseWriter, r *http.Request, status int, view djdView) {
	h.Shell.RenderStatus(w, r, status, shell.Page{Title: "Dispatch Job Descriptors", Path: djdPath}, djdPage(view))
}

func (h *DispatchJobDescriptors) listView(ctx context.Context, ac *auth.AuthContext, q listQuery) (djdView, error) {
	all, err := h.Store.FindAll(ctx, nil)
	if err != nil {
		return djdView{}, usecase.Internal("REPO", "find_all failed", err)
	}
	visible, err := dispatchjobdescriptor.NewReach(ac, h.Apps).Visible(ctx, all)
	if err != nil {
		return djdView{}, err
	}
	return buildDjdView(ac, q, visible), nil
}

// buildDjdView applies the search (code, name, application or description
// contains the text, any case), sort and paging.
func buildDjdView(ac *auth.AuthContext, q listQuery, all []dispatchjobdescriptor.DispatchJobDescriptor) djdView {
	needle := strings.ToLower(q.Q)
	shown := make([]dispatchjobdescriptor.DispatchJobDescriptor, 0, len(all))
	for _, d := range all {
		if needle == "" || slices.ContainsFunc([]string{d.Code, d.Name, d.ApplicationCode, deref(d.Description)}, func(s string) bool {
			return strings.Contains(strings.ToLower(s), needle)
		}) {
			shown = append(shown, d)
		}
	}
	slices.SortStableFunc(shown, func(a, b dispatchjobdescriptor.DispatchJobDescriptor) int {
		var c int
		switch q.Sort {
		case "name":
			c = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case "application":
			c = strings.Compare(a.ApplicationCode, b.ApplicationCode)
		case "updated":
			c = a.UpdatedAt.Compare(b.UpdatedAt)
		default:
			c = strings.Compare(a.Code, b.Code)
		}
		if q.Dir == kit.SortDesc {
			c = -c
		}
		return c
	})
	v := djdView{Perms: djdPermsFor(ac), Total: len(shown)}
	var lo, hi int
	q.Page, v.Pages, lo, hi = q.pageBounds(len(shown))
	v.Page, v.Query = q.Page, q
	for _, d := range shown[lo:hi] {
		v.Rows = append(v.Rows, djdRow{
			ID: d.ID, Code: d.Code, Application: d.ApplicationCode, Name: d.Name, Description: deref(d.Description),
			Updated: d.UpdatedAt, EditHref: djdURL(d.ID, "edit"), DeleteHref: djdURL(d.ID, "delete"),
		})
	}
	return v
}

func djdURL(id, action string) string { return djdPath + "/" + url.PathEscape(id) + "/" + action }

func (v djdView) patchTable(sse *ds.SSE) error {
	// Replaced, not morphed: a morph resets each row's <time> (see patchDjTable).
	return errors.Join(sse.Patch(djdTable(v), ds.WithMode(ds.ModeReplace)), sse.Patch(kit.Paginator(v.pager())))
}

// descriptor loads the descriptor the URL names, with the reads' checks: not
// found, then the caller's reach to its application.
func (h *DispatchJobDescriptors) descriptor(ctx context.Context, ac *auth.AuthContext, r *http.Request) (*dispatchjobdescriptor.DispatchJobDescriptor, error) {
	id := chi.URLParam(r, "id")
	if !kit.ValidID(id) {
		return nil, httperror.NotFound("DispatchJobDescriptor", id)
	}
	d, err := h.Store.FindByID(ctx, id)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if d == nil {
		return nil, httperror.NotFound("DispatchJobDescriptor", id)
	}
	ok, err := dispatchjobdescriptor.NewReach(ac, h.Apps).Reaches(ctx, d.ApplicationCode)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, httperror.Forbidden("No access to this dispatch job descriptor")
	}
	return d, nil
}

// ── add / edit ─────────────────────────────────────────────────────────

// djdForm is the add dialog (EditID empty) or the edit dialog of EditID; the
// code is fixed once created, so the edit dialog shows it read-only.
type djdForm struct {
	EditID                  string
	Code, Name, Description string
	Errs                    formErrors
	Open                    bool
}

func (f djdForm) dialogID() string {
	if f.EditID != "" {
		return djdEditDialog
	}
	return djdAddDialog
}

func (f djdForm) id(key string) string         { return fieldID(f.dialogID(), key) }
func (f djdForm) fieldError(key string) string { return f.Errs.Fields[key] }

func (f djdForm) fields() []templ.Component {
	return []templ.Component{djdField(f, "code"), djdField(f, "name"), djdField(f, "description")}
}

func (f djdForm) firstInvalid() string {
	for _, k := range []string{"code", "name", "description"} {
		if f.fieldError(k) != "" {
			return f.id(k)
		}
	}
	return ""
}

func (f djdForm) dialog() kit.FormDialogProps {
	if f.EditID != "" {
		return kit.FormDialogProps{
			ID: djdEditDialog, Signal: djdEditSignal, Action: djdURL(f.EditID, "edit"), Open: f.Open, Error: f.Errs.Form,
			Title: "Edit Descriptor", SubmitLabel: "Save", RequireChange: true,
		}
	}
	return kit.FormDialogProps{
		ID: djdAddDialog, Signal: djdAddSignal, Action: djdPath + "/new", Open: f.Open, Error: f.Errs.Form,
		Title: "Add Descriptor", Description: "Name the dispatch jobs of one code.", SubmitLabel: "Add Descriptor",
	}
}

func (f djdForm) fieldProps(key, label, help string, required bool) kit.FieldProps {
	return kit.FieldProps{Label: label, For: f.id(key), Required: required, Description: help, Error: f.fieldError(key), Attrs: templ.Attributes{"id": f.id(key) + "-field"}}
}

func (f djdForm) describedBy(key string) string {
	if f.fieldError(key) != "" {
		return f.id(key) + "-err"
	}
	return ""
}

func submittedDjdForm(r *http.Request) djdForm {
	return djdForm{
		Code:        strings.TrimSpace(r.PostFormValue("code")),
		Name:        strings.TrimSpace(r.PostFormValue("name")),
		Description: strings.TrimSpace(r.PostFormValue("description")),
	}
}

func (h *DispatchJobDescriptors) addForm(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanCreateDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.showDialog(w, r, ac, djdFormDialog(djdForm{Open: true}), http.StatusOK)
}

func (h *DispatchJobDescriptors) add(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	f := submittedDjdForm(r)
	if err := auth.CanCreateDispatchJobDescriptors(ac); err != nil {
		f.Errs.apply(r, err, nil)
		h.formFailed(w, r, ac, f)
		return
	}
	if _, err := h.Ops.Create(ctx, djdops.CreateCommand{Code: f.Code, Name: f.Name, Description: optionalText(f.Description)}); err != nil {
		f.Errs.apply(r, err, djdFieldCodes)
		h.formFailed(w, r, ac, f)
		return
	}
	h.changed(w, r, ac, djdAddDialog, flashDjdCreated, "Descriptor for \""+f.Code+"\" added")
}

func (h *DispatchJobDescriptors) editForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanUpdateDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	d, err := h.descriptor(ctx, ac, r)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	f := djdForm{EditID: d.ID, Code: d.Code, Name: d.Name, Description: deref(d.Description), Open: true}
	h.showDialog(w, r, ac, djdFormDialog(f), http.StatusOK)
}

func (h *DispatchJobDescriptors) edit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanUpdateDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	d, err := h.descriptor(ctx, ac, r)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	f := submittedDjdForm(r)
	f.EditID, f.Code = d.ID, d.Code
	// A blank description clears it (the API's rule for a sent blank).
	if err := h.Ops.Update(ctx, djdops.UpdateCommand{ID: d.ID, Name: &f.Name, Description: &f.Description}); err != nil {
		f.Errs.apply(r, err, djdFieldCodes)
		h.formFailed(w, r, ac, f)
		return
	}
	h.changed(w, r, ac, djdEditDialog, flashDjdUpdated, "Descriptor for \""+d.Code+"\" updated")
}

func (h *DispatchJobDescriptors) formFailed(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, f djdForm) {
	if ds.IsDatastar(r) {
		patchFormFailure(ds.NewSSE(w, r), r, f.dialogID(), f.fields(), f.Errs.Form, f.firstInvalid())
		return
	}
	f.Open = true
	h.showDialog(w, r, ac, djdFormDialog(f), cmp.Or(f.Errs.Status, http.StatusUnprocessableEntity))
}

// ── delete ─────────────────────────────────────────────────────────────

func (h *DispatchJobDescriptors) deleteForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanDeleteDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	d, err := h.descriptor(ctx, ac, r)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.showDialog(w, r, ac, djdDeleteDialogC(d.ID, d.Code, d.Name), http.StatusOK)
}

func (h *DispatchJobDescriptors) delete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanDeleteDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	d, err := h.descriptor(ctx, ac, r)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if err := h.Ops.Delete(ctx, d.ID); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.changed(w, r, ac, "", flashDjdDeleted, "Descriptor for \""+d.Code+"\" deleted")
}

// ── shared ─────────────────────────────────────────────────────────────

// changed answers a successful change: a native post redirects to the list
// with the flash key; a Datastar one closes the dialog (if any), re-renders
// the table the user is on (when they may view it) and flashes detail.
func (h *DispatchJobDescriptors) changed(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, dialogID, flashKey, detail string) {
	ctx := r.Context()
	if !ds.IsDatastar(r) {
		h.Shell.SetFlash(w, flashKey)
		http.Redirect(w, r, djdPath, http.StatusSeeOther)
		return
	}
	sse := ds.NewSSE(w, r)
	if dialogID != "" {
		if err := sse.CloseDialog(dialogID); err != nil {
			slog.DebugContext(ctx, "ui: descriptor dialog close not delivered", "err", err)
		}
	}
	if auth.CanReadDispatchJobDescriptors(ac) == nil {
		view, err := h.listView(ctx, ac, refererList(r, djdList))
		if err != nil {
			h.Shell.FailSSE(sse, r, err)
			return
		}
		if err := view.patchTable(sse); err != nil {
			slog.DebugContext(ctx, "ui: descriptors table patch not delivered", "err", err)
		}
	}
	if err := shell.Flash(sse, success(detail)); err != nil {
		slog.DebugContext(ctx, "ui: descriptors flash not delivered", "err", err)
	}
}

func (h *DispatchJobDescriptors) showDialog(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, dialog templ.Component, status int) {
	if ds.IsDatastar(r) {
		if err := patchDialogSlot(ds.NewSSE(w, r), djdDialogSlot, dialog); err != nil {
			slog.DebugContext(r.Context(), "ui: descriptors dialog patch not delivered", "err", err)
		}
		return
	}
	// The native page around the dialog is the list: the view permission's.
	if err := auth.CanReadDispatchJobDescriptors(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view, err := h.listView(r.Context(), ac, parseListQuery(nil, djdList))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view.Dialog = dialog
	h.renderPage(w, r, status, view)
}
