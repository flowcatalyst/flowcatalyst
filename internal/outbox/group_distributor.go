package outbox

import "sync"

// GroupDistributor enforces FIFO ordering within a message group. It stops
// advancing a group as soon as one of its items is still to be delivered (a
// retryable failure, a 429, an item put back unsent) — releasing the rest of
// that group's already-claimed items so they re-run in order behind it, rather
// than being delivered ahead of a not-yet-succeeded item. When blockOnError is
// set it also stops at an item the platform refused for good (the OB4
// block-on-error guarantee); without it the group carries on past such an
// item. Items without a message_group dispatch in parallel (no ordering). The
// number of groups draining concurrently is capped by maxConcurrentGroups (OB7).
//
// Architecturally this is an in-memory per-group queue + block-on-error
// semantics, driven by the DB-claim poll loop rather than a long-lived
// per-group actor.
type GroupDistributor struct {
	mu     sync.Mutex
	groups map[string]*groupQueue

	blockOnError bool
	sem          chan struct{} // group-concurrency semaphore; nil = unbounded
}

// groupStep is what one item's dispatch means for the rest of its group's drain.
type groupStep int

const (
	// stepDelivered: the item is delivered; the group goes on.
	stepDelivered groupStep = iota
	// stepFailed: the item is not to be sent again in order (the platform
	// refused it for good, or it was delivered and the delivery not recorded,
	// which crash recovery returns); the group stops with blockOnError and goes
	// on past it without.
	stepFailed
	// stepUndelivered: the item is still to be delivered (a retryable failure,
	// a 429, put back unsent); the group stops whatever blockOnError says, so
	// that no later item is sent ahead of it.
	stepUndelivered
)

// groupWork is one item's dispatch + its release-on-block hook.
type groupWork struct {
	// dispatch runs the item and says whether the group goes on (groupStep).
	dispatch func() groupStep
	// onAbort releases an undispatched item back to PENDING when the group
	// blocks before reaching it.
	onAbort func()
}

type groupQueue struct {
	pending []groupWork
	running bool
}

// NewGroupDistributor builds a distributor. maxConcurrentGroups <= 0 leaves
// group concurrency unbounded; blockOnError also stops a group on an item that
// failed for good (stepFailed), not only on one still to be delivered.
func NewGroupDistributor(maxConcurrentGroups int, blockOnError bool) *GroupDistributor {
	d := &GroupDistributor{groups: make(map[string]*groupQueue), blockOnError: blockOnError}
	if maxConcurrentGroups > 0 {
		d.sem = make(chan struct{}, maxConcurrentGroups)
	}
	return d
}

// Submit dispatches work for an item, respecting FIFO order within its
// message_group. When dispatch answers that the group stops (stepUndelivered,
// or stepFailed with blockOnError), the group's remaining items are released
// via onAbort and the group stops for this drain. Ungrouped items run
// immediately in parallel and ignore the answer.
func (d *GroupDistributor) Submit(item Item, dispatch func() groupStep, onAbort func()) {
	if item.MessageGroup == nil || *item.MessageGroup == "" {
		go dispatch()
		return
	}
	group := *item.MessageGroup
	d.mu.Lock()
	q, ok := d.groups[group]
	if !ok {
		q = &groupQueue{}
		d.groups[group] = q
	}
	q.pending = append(q.pending, groupWork{dispatch: dispatch, onAbort: onAbort})
	shouldStart := !q.running
	if shouldStart {
		q.running = true
	}
	d.mu.Unlock()

	if shouldStart {
		go d.drain(group)
	}
}

func (d *GroupDistributor) drain(group string) {
	// OB7: cap concurrently-draining groups. Blocking here (not the poll loop)
	// queues the group's drain until a slot frees.
	if d.sem != nil {
		d.sem <- struct{}{}
		defer func() { <-d.sem }()
	}
	for {
		d.mu.Lock()
		q := d.groups[group]
		if q == nil || len(q.pending) == 0 {
			// Fully drained — drop the entry so `groups` doesn't accumulate
			// one empty groupQueue per message-group ID ever seen (unbounded
			// growth with high-cardinality groups). A later Submit re-creates
			// it.
			delete(d.groups, group)
			d.mu.Unlock()
			return
		}
		work := q.pending[0]
		q.pending = q.pending[1:]
		d.mu.Unlock()

		if step := work.dispatch(); step == stepDelivered || (step == stepFailed && !d.blockOnError) {
			continue
		}
		// This item is still to be delivered, or failed with block-on-error.
		// Release the rest of the group's claimed-but-undispatched items so they
		// re-run in order on the next poll, behind it, and stop draining this
		// group. The
		// entry is dropped (not just flagged idle) for the same GC reason as
		// the empty exit above; items Submitted to it before the delete are
		// in `remaining` and released via onAbort.
		d.mu.Lock()
		remaining := q.pending
		delete(d.groups, group)
		d.mu.Unlock()
		for _, w := range remaining {
			if w.onAbort != nil {
				w.onAbort()
			}
		}
		return
	}
}
