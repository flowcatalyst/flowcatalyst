package pages

import (
	"context"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
)

type fakeSubNames struct {
	names map[string]string
	calls int
}

func (f *fakeSubNames) NamesByIDs(_ context.Context, ids []string) (map[string]string, error) {
	f.calls++
	out := map[string]string{}
	for _, id := range ids {
		if n, ok := f.names[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

type fakeCodeNames struct {
	names map[string]string
	calls int
}

func (f *fakeCodeNames) NamesByCodes(_ context.Context, codes []string) (map[string]string, error) {
	f.calls++
	out := map[string]string{}
	for _, c := range codes {
		if n, ok := f.names[c]; ok {
			out[c] = n
		}
	}
	return out, nil
}

// The grid's and the drawer's Descriptor name each job at read time: the
// subscription's name, else the catalogue's name for the code, else the
// stored descriptor, else the code. One read of each kind per page.
func TestDispatchJobs_NamesJobsAtReadTime(t *testing.T) {
	h := newDJHarness()
	sub := "sub_orders0000001"
	stored := "Stored words"
	bySub := djJob("djb_10", "orders:sales:order:placed", common.DispatchCompleted, "", 1)
	bySub.SubscriptionID, bySub.Descriptor = &sub, &stored
	byCatalogue := djJob("djb_11", "orders:billing:invoice:export", common.DispatchCompleted, "", 2)
	byCatalogue.Descriptor = &stored
	byStored := djJob("djb_12", "orders:billing:invoice:void", common.DispatchCompleted, "", 3)
	byStored.Descriptor = &stored
	byCode := djJob("djb_13", "orders:billing:invoice:refund", common.DispatchCompleted, "", 4)
	h.store.jobs = []dispatchjob.DispatchJob{bySub, byCatalogue, byStored, byCode}
	subs := &fakeSubNames{names: map[string]string{sub: "Notify Value of orders"}}
	codes := &fakeCodeNames{names: map[string]string{"orders:billing:invoice:export": "Export invoice"}}
	h.labels = dispatchjobdescriptor.Labeler{Subscriptions: subs, Descriptors: codes}

	body := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	mustContain(t, body,
		`<span class="text-sm">Notify Value of orders</span>`,
		`<span class="text-sm">Export invoice</span>`,
		`<span class="text-sm">Stored words</span>`,
		`<span class="text-sm">orders:billing:invoice:refund</span>`)
	if subs.calls != 1 || codes.calls != 1 {
		t.Errorf("reads per page: subscriptions %d, catalogue %d; want one each", subs.calls, codes.calls)
	}

	for id, want := range map[string]string{
		"djb_10": "Notify Value of orders", "djb_11": "Export invoice",
		"djb_12": "Stored words", "djb_13": "orders:billing:invoice:refund",
	} {
		drawer := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/" + id})
		mustContain(t, drawer, want)
	}
}
