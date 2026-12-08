package sqs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/queue"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

const (
	// deleteBatchMax is SQS's hard limit on entries per DeleteMessageBatch.
	deleteBatchMax = 10
	// deleteMaxHelpers is how many transient helper drainers may run beside the
	// one primary drainer, so a slow round trip does not cap a queue at
	// deleteBatchMax deletes per round trip. Helpers exist only under load.
	deleteMaxHelpers = 3
	// deleteQueueDepth is how many acks may wait for a drainer before further
	// acks block on enqueue (still honouring their context).
	deleteQueueDepth = 1024
)

// deleteLingerMax is the longest the primary drainer holds a partial batch,
// measured from its first ack. A full batch (10) never waits, and an urgent ack
// (ordered message) cuts the batch at once, so the cap only bites on slow
// queues. A var so tests can change it; deleteBatcher.lingerMax overrides it
// per queue.
var deleteLingerMax = 5 * time.Second

var errBatcherStopped = errors.New("sqs consumer stopped")

// deleteItem is one ack waiting for its DeleteMessageBatch entry's outcome.
type deleteItem struct {
	receipt string
	done    chan error    // buffered(1), or nil for fire-and-forget duplicate deletes
	pending *pendingEntry // pending-delete marker, completed when this item is answered (nil ok)
	// urgent marks an ordered message's ack: the primary sends the batch that
	// takes it at once instead of lingering. The mark travels with the ack, so
	// it is spent exactly when the ack is taken, by whichever drainer takes it.
	urgent bool
	// bestEffort marks a duplicate redelivery delete enqueued from Poll without
	// blocking: it is coalesced into DeleteMessageBatch, does not bump q.acked,
	// and has no waiting caller.
	bestEffort bool
}

// deleteItems recycles items (and their done channels), which otherwise cost
// two allocations per ack.
//
// An item is returned ONLY by the caller that owns it, and only when no drainer
// can still touch it: either it was never enqueued, or the caller has received
// its outcome from done (the drainer's last act on an item is that send). A
// caller that gives up early (ctx cancelled, stop) while the item may still be
// queued or in a batch just drops it for the GC — the drainer will still finish
// it, so done may yet receive a value and the item must not be reused.
var deleteItems = sync.Pool{New: func() any { return &deleteItem{done: make(chan error, 1)} }}

func getDeleteItem(receipt string, pending *pendingEntry) *deleteItem {
	it := deleteItems.Get().(*deleteItem)
	it.receipt, it.pending, it.urgent, it.bestEffort = receipt, pending, false, false
	return it
}

// putDeleteItem resets it and returns it to the pool. done must be empty.
func putDeleteItem(it *deleteItem) {
	it.receipt, it.pending, it.urgent, it.bestEffort = "", nil, false, false
	deleteItems.Put(it)
}

// finish answers the item and completes its pending-delete marker.
func (it *deleteItem) finish(q *Queue, err error) {
	q.markDeleteDone(it.pending)
	if it.done != nil {
		it.done <- err
	}
}

// deleteBatcher coalesces concurrent acks into DeleteMessageBatch calls. One
// primary drainer per queue takes the first ack, then lingers up to
// the linger cap (or until it holds 10, or until it takes an urgent ack) before sending. When acks pile up
// faster than that (a full batch already waiting), up to deleteMaxHelpers
// transient helpers drain immediately-available acks and exit once the channel
// is empty. Each caller still blocks until the broker answered for ITS receipt.
// The zero value is usable; everything is created lazily.
type deleteBatcher struct {
	initOnce  sync.Once
	startOnce sync.Once
	stopOnce  sync.Once
	drainers  sync.WaitGroup // lets tests wait for drainers to exit after stop
	helpers   atomic.Int32   // running helper drainers, <= deleteMaxHelpers
	enqueued  atomic.Int64   // acks placed on items so far; lets tests wait for a known number
	lingerMax time.Duration  // per-queue linger cap; zero = deleteLingerMax

	// takeMu guards primarySending. A helper may take acks only while the
	// primary is inside a broker round trip (primarySending), and checks that
	// under takeMu; the primary clears the flag under takeMu. So while the
	// primary is idle or lingering it is the only taker: a helper can never
	// split a burst of 10 so that the primary lingers on a remainder.
	takeMu         sync.Mutex
	primarySending bool

	items   chan *deleteItem
	stopCh  chan struct{}
	baseCtx context.Context // cancelled on stop; parents every batch call
	cancel  context.CancelFunc
}

func (b *deleteBatcher) init() {
	b.initOnce.Do(func() {
		b.items = make(chan *deleteItem, deleteQueueDepth)
		b.stopCh = make(chan struct{})
		b.baseCtx, b.cancel = context.WithCancel(context.Background())
	})
}

// stop ends the drainers and fails every ack still waiting.
func (b *deleteBatcher) stop() {
	b.init()
	b.stopOnce.Do(func() {
		close(b.stopCh)
		b.cancel()
	})
}

// delete enqueues receipt and waits for its entry's outcome, ctx, or stop.
func (b *deleteBatcher) delete(ctx context.Context, q *Queue, receipt string, pending *pendingEntry) error {
	b.init()
	b.startOnce.Do(func() {
		b.drainers.Add(1)
		go b.drain(q)
	})
	it := getDeleteItem(receipt, pending)
	it.urgent = queue.IsUrgentAck(ctx) // set before the send that publishes it
	select {
	case b.items <- it:
		b.enqueued.Add(1)
	case <-ctx.Done():
		q.markDeleteDone(pending) // never enqueued: nothing will complete it
		putDeleteItem(it)
		return ctx.Err()
	case <-b.stopCh:
		q.markDeleteDone(pending)
		putDeleteItem(it)
		return errBatcherStopped
	}
	b.maybeStartHelper(q)
	select {
	case err := <-it.done:
		putDeleteItem(it) // answered: the drainer is finished with it
		return err
	case <-ctx.Done():
		select {
		case <-b.stopCh:
			q.markDeleteDone(pending) // drainers are gone; nothing else will (idempotent)
		default: // the drainer still completes the item
		}
		return ctx.Err()
	case <-b.stopCh:
		// Prefer a real outcome if the drainer already answered.
		select {
		case err := <-it.done:
			putDeleteItem(it)
			return err
		default:
			q.markDeleteDone(pending) // the drainers are gone; nothing else will (idempotent)
			return errBatcherStopped
		}
	}
}

// deleteAsync enqueues a best-effort, non-blocking delete (used by Poll for
// redeliveries of already-acked messages) so duplicate storms coalesce into
// DeleteMessageBatch instead of issuing sequential DeleteMessage RPCs on the
// poll goroutine. If the queue is full or stopped the redelivery is simply
// dropped and will be caught again on its next visibility expiry.
func (b *deleteBatcher) deleteAsync(q *Queue, receipt string) {
	b.init()
	select {
	case <-b.stopCh:
		return
	default:
	}
	b.startOnce.Do(func() {
		b.drainers.Add(1)
		go b.drain(q)
	})
	it := &deleteItem{receipt: receipt, bestEffort: true}
	select {
	case b.items <- it:
		b.enqueued.Add(1)
		b.maybeStartHelper(q)
	default:
	}
}

// maybeStartHelper starts a transient helper when a full batch is already
// waiting and fewer than deleteMaxHelpers are running.
func (b *deleteBatcher) maybeStartHelper(q *Queue) {
	if len(b.items) < deleteBatchMax {
		return
	}
	// Helpers exist for when the primary is stuck in a round trip. If it is
	// idle or lingering it will take the waiting acks itself, in one batch.
	b.takeMu.Lock()
	sending := b.primarySending
	b.takeMu.Unlock()
	if !sending {
		return
	}
	select {
	case <-b.stopCh:
		return
	default:
	}
	for {
		n := b.helpers.Load()
		if n >= deleteMaxHelpers {
			return
		}
		if b.helpers.CompareAndSwap(n, n+1) {
			break
		}
	}
	b.drainers.Add(1)
	go b.helper(q)
}

// failWaiting answers every queued ack with errBatcherStopped.
func (b *deleteBatcher) failWaiting(q *Queue) {
	for {
		select {
		case it := <-b.items:
			it.finish(q, errBatcherStopped)
		default:
			return
		}
	}
}

// drain is the primary drainer: block for the first ack, linger for more, send.
func (b *deleteBatcher) drain(q *Queue) {
	defer b.drainers.Done()
	for {
		select {
		case <-b.stopCh:
			b.failWaiting(q)
			return
		case first := <-b.items:
			batch := make([]*deleteItem, 1, deleteBatchMax)
			batch[0] = first
			urgent := first.urgent
			if !urgent {
				linger := b.lingerMax
				if linger <= 0 {
					linger = deleteLingerMax
				}
				timer := time.NewTimer(linger)
			fill:
				for len(batch) < deleteBatchMax {
					select {
					case it := <-b.items:
						batch = append(batch, it)
						if it.urgent {
							urgent = true
							break fill
						}
					case <-timer.C:
						break fill
					case <-b.stopCh:
						timer.Stop()
						for _, it := range batch {
							it.finish(q, errBatcherStopped)
						}
						b.failWaiting(q)
						return
					}
				}
				timer.Stop()
			}
			if urgent {
				// The batch holds an ordered message's ack: add what is already
				// queued behind it and send now. An urgent ack that does not
				// fit stays queued with its own mark and cuts the batch that
				// takes it; nothing else is carried over, so no later batch is
				// cut short on its account.
			drain:
				for len(batch) < deleteBatchMax {
					select {
					case it := <-b.items:
						batch = append(batch, it)
					default:
						break drain
					}
				}
			}
			b.takeMu.Lock()
			b.primarySending = true
			b.takeMu.Unlock()
			// Acks that queued up while this batch was being collected found the
			// primary not sending and started no helper; nothing else will
			// trigger one, so start the helpers they are owed now.
			for range deleteMaxHelpers {
				b.maybeStartHelper(q)
			}
			q.sendDeleteBatch(b.baseCtx, batch)
			b.takeMu.Lock()
			b.primarySending = false
			b.takeMu.Unlock()
		}
	}
}

// helper drains immediately-available acks without lingering and exits when
// none are left (or on stop).
func (b *deleteBatcher) helper(q *Queue) {
	defer b.drainers.Done()
	defer b.helpers.Add(-1)
	for {
		select {
		case <-b.stopCh:
			b.failWaiting(q)
			return
		default:
		}
		var batch []*deleteItem
		b.takeMu.Lock()
		if b.primarySending { // else the primary is free and takes the acks itself
		fill:
			for len(batch) < deleteBatchMax {
				select {
				case it := <-b.items:
					batch = append(batch, it)
				default:
					break fill
				}
			}
		}
		b.takeMu.Unlock()
		if len(batch) == 0 {
			return
		}
		q.sendDeleteBatch(b.baseCtx, batch)
	}
}

// sendDeleteBatch issues one DeleteMessageBatch (bounded by apiCallTimeout) and
// answers every item: a whole-call error fails all of them, a Failed entry fails
// just its own. Entry Ids are the batch index.
func (q *Queue) sendDeleteBatch(parent context.Context, batch []*deleteItem) {
	entries := make([]sqstypes.DeleteMessageBatchRequestEntry, len(batch))
	for i, it := range batch {
		entries[i] = sqstypes.DeleteMessageBatchRequestEntry{
			Id:            aws.String(strconv.Itoa(i)),
			ReceiptHandle: aws.String(it.receipt),
		}
	}
	ctx, cancel := callCtx(parent)
	out, err := q.client.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{
		QueueUrl: aws.String(q.queueURL),
		Entries:  entries,
	})
	cancel()
	if err != nil {
		err = fmt.Errorf("DeleteMessageBatch: %w", err)
		slog.Warn("sqs DeleteMessageBatch failed", "queue", q.queueName, "entries", len(batch), "err", err)
		for _, it := range batch {
			it.finish(q, err)
		}
		return
	}
	if len(out.Failed) == 0 {
		var acked uint64
		for _, it := range batch {
			if !it.bestEffort {
				acked++
			}
			it.finish(q, nil)
		}
		if acked > 0 {
			q.acked.Add(acked)
		}
		return
	}
	failed := make(map[string]sqstypes.BatchResultErrorEntry, len(out.Failed))
	for _, f := range out.Failed {
		if f.Id != nil {
			failed[*f.Id] = f
		}
	}
	for i, it := range batch {
		if f, bad := failed[strconv.Itoa(i)]; bad {
			slog.Warn("sqs DeleteMessageBatch entry failed", "queue", q.queueName,
				"code", aws.ToString(f.Code), "message", aws.ToString(f.Message))
			it.finish(q, fmt.Errorf("DeleteMessageBatch entry: %s: %s", aws.ToString(f.Code), aws.ToString(f.Message)))
			continue
		}
		if !it.bestEffort {
			q.acked.Add(1)
		}
		it.finish(q, nil)
	}
}
