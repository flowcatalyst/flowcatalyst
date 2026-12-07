package outbox

import (
	"context"
	"log/slog"
	"sync"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// groupBatcher dispatches grouped outbox items in cross-group head-of-line
// waves while preserving strict per-group FIFO ordering and block-on-error
// semantics:
//
//   - At most one item per message_group is in flight at any instant. A
//     group's next item is never sent until its predecessor succeeds (or is
//     refused with BlockOnError=false).
//   - The head-of-line items of distinct ready groups of the same ItemType are
//     packed into a single HTTP batch request (cut by BatchSize and
//     MaxRequestBytes, and bisected on 413 / whole-request 400 / 403), turning
//     N single-item requests across N distinct groups into 1 batch request and
//     1 bulk MarkSuccess.
//   - A group whose head item fails retryably, is rate-limited, loses
//     leadership, or is terminally refused with BlockOnError=true aborts and
//     releases all of its remaining queued items back to PENDING untouched,
//     without affecting peer groups in the same wave.
type groupBatcher struct {
	mu       sync.Mutex
	queues   map[string][]Item // per-group FIFO of claimed items waiting for dispatch
	inFlight map[string]bool   // groups currently having their head item dispatched
	order    []string          // ready groups (have queued items and not inFlight)
	queued   map[string]bool   // groups currently listed in order

	sem chan struct{} // bounds concurrently-executing waves; nil = unbounded
}

func newGroupBatcher(maxConcurrent int) *groupBatcher {
	b := &groupBatcher{
		queues:   make(map[string][]Item),
		inFlight: make(map[string]bool),
		queued:   make(map[string]bool),
	}
	if maxConcurrent > 0 {
		b.sem = make(chan struct{}, maxConcurrent)
	}
	return b
}

// enqueue appends claimed grouped items (already sorted in written order) to
// their per-group queues and returns all newly-ready head-of-line waves
// partitioned by ItemType. Each returned wave contains at most one item per
// message_group.
func (b *groupBatcher) enqueue(items []Item) [][]Item {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range items {
		g := *it.MessageGroup
		b.queues[g] = append(b.queues[g], it)
		if !b.inFlight[g] && !b.queued[g] {
			b.order = append(b.order, g)
			b.queued[g] = true
		}
	}
	return b.popWavesLocked()
}

// popWaves pops the head item of every currently-ready group, marks those
// groups in-flight, and partitions the head items by ItemType.
func (b *groupBatcher) popWaves() [][]Item {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.popWavesLocked()
}

func (b *groupBatcher) popWavesLocked() [][]Item {
	if len(b.order) == 0 {
		return nil
	}
	var typeOrder []common.OutboxItemType
	byType := make(map[common.OutboxItemType][]Item)
	for _, g := range b.order {
		delete(b.queued, g)
		q := b.queues[g]
		if len(q) == 0 {
			delete(b.queues, g)
			continue
		}
		head := q[0]
		if len(q) == 1 {
			delete(b.queues, g)
		} else {
			b.queues[g] = q[1:]
		}
		b.inFlight[g] = true
		if _, ok := byType[head.ItemType]; !ok {
			typeOrder = append(typeOrder, head.ItemType)
		}
		byType[head.ItemType] = append(byType[head.ItemType], head)
	}
	b.order = b.order[:0]
	waves := make([][]Item, len(typeOrder))
	for i, t := range typeOrder {
		waves[i] = byType[t]
	}
	return waves
}

// finishGroup completes the in-flight head item for group. When advance is
// true and more items are queued for group, it becomes ready for the next
// wave. When advance is false, all remaining queued items for group are
// removed and returned to be released back to PENDING.
func (b *groupBatcher) finishGroup(group string, advance bool) (aborted []Item, newlyReady bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.finishGroupLocked(group, advance)
}

func (b *groupBatcher) finishGroupLocked(group string, advance bool) (aborted []Item, newlyReady bool) {
	delete(b.inFlight, group)
	q := b.queues[group]
	if !advance {
		delete(b.queues, group)
		return q, false
	}
	if len(q) == 0 {
		delete(b.queues, group)
		return nil, false
	}
	if !b.queued[group] {
		b.order = append(b.order, group)
		b.queued[group] = true
	}
	return nil, true
}

// finishWave finalizes every group in a completed wave under one lock,
// returning all aborted trailing items and any next-round waves now ready.
func (b *groupBatcher) finishWave(items []Item, advance []bool) (aborted []Item, nextWaves [][]Item) {
	b.mu.Lock()
	defer b.mu.Unlock()
	anyReady := false
	for i, it := range items {
		ab, ready := b.finishGroupLocked(*it.MessageGroup, advance[i])
		aborted = append(aborted, ab...)
		if ready {
			anyReady = true
		}
	}
	if anyReady {
		nextWaves = b.popWavesLocked()
	}
	return aborted, nextWaves
}

// dispatchGroupedWaves launches one goroutine per wave.
func (p *Processor) dispatchGroupedWaves(ctx context.Context, waves [][]Item) {
	for _, wave := range waves {
		go p.runGroupedWave(ctx, wave)
	}
}

// runGroupedWave dispatches one wave of head-of-line items from distinct
// message groups (all of the same ItemType), settles each group independently,
// and launches any follow-up waves for groups that advanced.
func (p *Processor) runGroupedWave(ctx context.Context, wave []Item) {
	if p.groupBatcher.sem != nil {
		select {
		case p.groupBatcher.sem <- struct{}{}:
		case <-ctx.Done():
			p.abortGroupedWave(ctx, wave)
			return
		}
	}
	releaseSem := func() {
		if p.groupBatcher.sem != nil {
			<-p.groupBatcher.sem
		}
	}

	// Filter out groups that became held, paused/blocked, or lost leadership
	// while waiting in the queue: never send a row ahead of an earlier failure.
	send := make([]Item, 0, len(wave))
	var preRelease []string
	var preAborted int
	for _, item := range wave {
		if !p.leading() || p.held(item) || !p.groups.IsActive(*item.MessageGroup) {
			ab, _ := p.groupBatcher.finishGroup(*item.MessageGroup, false)
			preRelease = append(preRelease, item.ID)
			for _, a := range ab {
				preRelease = append(preRelease, a.ID)
			}
			preAborted += 1 + len(ab)
			continue
		}
		send = append(send, item)
	}
	if len(preRelease) > 0 {
		p.releaseIDs(ctx, preRelease)
		p.inFlight.Add(-int64(preAborted))
	}
	if len(send) == 0 {
		releaseSem()
		return
	}

	outcomes, _ := p.dispatcher.sendCutGrouped(ctx, send, p.cfg.BatchSize, p.maxRequestBytes())

	advance := make([]bool, len(send))
	var succeededIdx []int
	var succeededIDs []string
	var release []string

	for i, item := range send {
		out, ok := outcomes[item.ID]
		if !ok {
			out = DispatchOutcome{Status: common.OutboxInternalError, Message: "no per-item result"}
		}
		if out.NotSent {
			release = append(release, item.ID)
			continue
		}
		if out.RetryAfter > 0 {
			p.hold(item, out.RetryAfter)
			release = append(release, item.ID)
			continue
		}
		switch {
		case out.Status == common.OutboxSuccess:
			succeededIdx = append(succeededIdx, i)
			succeededIDs = append(succeededIDs, item.ID)
		case out.Status.IsRetryable():
			// Hold before requeueing to PENDING so no poll claims ahead of the hold.
			p.backoff(holdKey(item), item, out)
			p.requeue(ctx, item, out)
		default:
			// Non-retryable refusal: keep failed status and block the group
			// when BlockOnError is enabled; otherwise allow the group to
			// advance past the refused row.
			p.refuse(ctx, item, out)
			if p.cfg.BlockOnError {
				p.groups.Block(*item.MessageGroup, item.ID, out.Message)
				slog.Warn("outbox message group blocked", "group", *item.MessageGroup, "id", item.ID, "error", out.Message)
			} else {
				advance[i] = true
			}
		}
	}

	if len(succeededIDs) > 0 {
		mctx, cancel := p.dbCtx(ctx)
		err := p.repo.MarkSuccess(mctx, succeededIDs)
		cancel()
		if err != nil {
			slog.Warn("outbox mark success failed (grouped wave)", "count", len(succeededIDs), "err", err)
		} else {
			p.totalSucceed.Add(uint64(len(succeededIDs)))
			for _, idx := range succeededIdx {
				p.recovered(holdKey(send[idx]))
				advance[idx] = true
			}
		}
	}

	aborted, nextWaves := p.groupBatcher.finishWave(send, advance)
	for _, a := range aborted {
		release = append(release, a.ID)
	}
	if len(release) > 0 {
		p.releaseIDs(ctx, release)
	}
	p.inFlight.Add(-int64(len(send) + len(aborted)))

	// Release our semaphore slot before launching follow-up waves so nextWaves
	// never contend on the slot we are leaving.
	releaseSem()
	p.dispatchGroupedWaves(ctx, nextWaves)
}

// abortGroupedWave releases every item in wave and any trailing queued items
// of their groups when ctx ends before the wave could start.
func (p *Processor) abortGroupedWave(ctx context.Context, wave []Item) {
	advance := make([]bool, len(wave))
	aborted, _ := p.groupBatcher.finishWave(wave, advance)
	ids := make([]string, 0, len(wave)+len(aborted))
	for _, it := range wave {
		ids = append(ids, it.ID)
	}
	for _, a := range aborted {
		ids = append(ids, a.ID)
	}
	p.releaseIDs(ctx, ids)
	p.inFlight.Add(-int64(len(ids)))
}
