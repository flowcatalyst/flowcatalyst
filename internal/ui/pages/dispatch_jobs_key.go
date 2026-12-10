package pages

import (
	"context"
	"errors"
	"slices"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	djops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
)

// The Find by key tab of the dispatch jobs page: see keysearch.go. A key finds
// the jobs raised from the events whose key matches, and the jobs whose own
// metadata key matches.

// keyView builds the Find by key view: the form, and the matches once a
// client, a key and a value are chosen. Nothing is read before that. A client
// outside the caller's scope is refused by the read (403), not shown as empty.
func (h *DispatchJobs) keyView(ctx context.Context, ac *auth.AuthContext, v djView) (djView, error) {
	q := v.Query
	keys, err := declaredKeyOptions(ctx, h.KeyDefs, h.KeyApps, ac)
	if err != nil {
		return djView{}, err
	}
	v.Key = &keyPanel{
		ID: djKeyID, FormID: djFormID, Live: djLiveGet,
		Clients: keyClientOptions(v.Facets[djFacetClients], q.Key.Client), Keys: withChosenOption(keys, q.Key.Key),
		Client: preselected(q.Key.Client, v.Facets[djFacetClients]), Key: q.Key.Key, Value: q.Key.Value, From: q.fromInput(), To: q.toInput(),
		NoKeys: len(keys) == 0,
	}
	if v.Key.NoKeys || !q.Key.ready() {
		return v, nil
	}
	if err := q.validate(); err != nil {
		return djView{}, err
	}
	// The narrowing filters, scoped to the caller as the list's are; the
	// dates bound the key match (KeyQuery), not the filter.
	p := djops.VisibleTo(ac, q.filterParams())
	// A client outside the caller's scope is refused before any read (the
	// repository refuses it again).
	if err := (searchkey.Query{ClientID: q.Key.Client}).CheckScope(p.AccessibleClientIDs); err != nil {
		return djView{}, err
	}
	p.Since, p.Until = nil, nil
	p, err = h.Jobs.ResolveRefs(ctx, p)
	if err != nil {
		return djView{}, readFailed(err, "resolve_refs failed")
	}
	since, until := q.customBounds()
	res, err := boundedRead(ctx, h.ReadLimit, func(ctx context.Context) (dispatchjob.KeyResult, error) {
		return h.Keys.FindByKey(ctx, dispatchjob.KeyQuery{ClientID: q.Key.Client, Key: q.Key.Key, Value: q.Key.Value, Since: since, Until: until}, p.AccessibleClientIDs, p)
	})
	if err != nil {
		return djView{}, readFailed(err, "find_by_key failed")
	}
	labels := h.Labels.Names(ctx, djLabelRefs(res.Jobs))
	for i := range res.Jobs {
		row := h.toRow(ctx, q, &res.Jobs[i], labels[i])
		row.CanRequeue = v.CanRequeue && slices.Contains(dispatchjob.RequeueableStatuses, res.Jobs[i].Status)
		row.CanRedrive = v.CanRedrive && res.Jobs[i].Status == common.DispatchCompleted
		v.Rows = append(v.Rows, row)
	}
	if res.CapReached {
		v.Key.Notice = keyCapText
	}
	return v, nil
}

// patchKey patches what a live read of the Find by key view changes: the
// table, the selection bar, the cap notice, the toolbar's live parts and the
// address. The form is left alone (the operator may be typing in it).
func (v djView) patchKey(sse *ds.SSE) error {
	errs := []error{
		patchDjTable(sse, v), sse.Patch(djBulkBar(v)), sse.Patch(keyNotice(*v.Key)),
		sse.PatchSignals(map[string]any{djSelSig: 0}),
		sse.Patch(kit.TableToolbarState(v.toolbar().State())),
	}
	for _, f := range djFacets {
		if f == djFacetClients {
			continue
		}
		p := v.facetProps(f)
		errs = append(errs, sse.Patch(kit.MultiSelectSummary(p)))
		if f != djFacetStatuses && f != djFacetApps {
			errs = append(errs, sse.Patch(kit.MultiSelectOptions(p)))
		}
	}
	errs = append(errs, sse.ReplaceURL(v.Query.URL()))
	return errors.Join(errs...)
}
