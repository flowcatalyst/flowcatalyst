package router_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/router"
)

func TestInFlightRedeliverySwapsReceiptHandle(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg := common.Message{ID: "msg_01", MediationType: common.MediationTypeHTTP, MediationTarget: "https://x"}
	im1 := common.NewInFlightMessage(&msg, "broker-1", "queue-a", "", "receipt-A")
	require.Equal(t, router.RegisterNew, tr.Register(im1))

	// Broker redelivers with a new receipt handle (visibility expired).
	im2 := common.NewInFlightMessage(&msg, "broker-1", "queue-a", "", "receipt-B")
	assert.Equal(t, router.RegisterRedelivery, tr.Register(im2))
	assert.Equal(t, "receipt-B", im1.ReceiptHandle, "receipt handle should be swapped onto the owner")

	assert.Equal(t, 1, tr.Count())
}

// TestInFlightExternalRequeueDoesNotContaminate pins the two bugs that made
// requeue storms self-sustaining: registering a requeued copy (same app id,
// different broker id) must NOT adopt its receipt handle onto the owner
// (handles are per-broker-message — the owner's ACK would delete the wrong
// SQS message) and must NOT leave a phantom byBroker entry that dedup-drops
// every future redelivery of the requeued message after the owner completes.
func TestInFlightExternalRequeueDoesNotContaminate(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg := common.Message{ID: "app-1"}
	owner := common.NewInFlightMessage(&msg, "broker-1", "queue-a", "", "receipt-orig")
	require.Equal(t, router.RegisterNew, tr.Register(owner))

	requeue := common.NewInFlightMessage(&msg, "broker-2", "queue-a", "", "receipt-requeue")
	assert.Equal(t, router.RegisterExternalRequeue, tr.Register(requeue))
	assert.Equal(t, "receipt-orig", owner.ReceiptHandle,
		"a requeued copy's receipt handle must not replace the owner's")

	// Owner completes; a leftover redelivery of the requeued broker message
	// must now register as NEW (processable), not be dropped as a duplicate
	// of a phantom entry.
	tr.Remove(owner.MessageID, owner.BrokerMessageID)
	again := common.NewInFlightMessage(&msg, "broker-2", "queue-a", "", "receipt-requeue-2")
	assert.Equal(t, router.RegisterNew, tr.Register(again),
		"no phantom byBroker entry may survive the requeue registration")
}

// TestInFlightBrokerIdScopedToQueue pins G11: the NATS broker id
// <streamSeq>:<consumerSeq> is unique only within one stream, so with several
// NATS-backed queues configured, two different queues' Nth message can share
// the exact same bare broker id ("9:9" on both S1/router and S2/router).
// Before this fix the tracker's byBroker index was keyed on the bare broker
// id, so registering S2's message classified it as a REDELIVERY of S1's
// still-in-flight message, swapped S1's receipt handle onto it, and later
// acking S1 sent S2's receipt handle to S1's consumer — a receipt the broker
// never issued there. Scoping the index to (QueueIdentifier, BrokerMessageID)
// is what a mutant that reverts to the bare id fails: it must classify the
// second stream's message as NEW, and CurrentReceipt for each message must
// return each stream's own handle, never the other's.
func TestInFlightBrokerIdScopedToQueue(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg1 := common.Message{ID: "s1-msg"}
	msg2 := common.Message{ID: "s2-msg"}

	// Both streams' 9th message shares the bare broker id "9:9".
	im1 := common.NewInFlightMessage(&msg1, "9:9", "S1/router", "", "S1:9")
	im2 := common.NewInFlightMessage(&msg2, "9:9", "S2/router", "", "S2:9")

	require.Equal(t, router.RegisterNew, tr.Register(im1), "S1's message must register")
	// Load-bearing: with an unscoped broker-id index this comes back
	// RegisterRedelivery (misclassified as another copy of im1), swapping
	// im1's receipt handle to "S2:9" and never tracking s2-msg under its own
	// application id.
	require.Equal(t, router.RegisterNew, tr.Register(im2),
		"S2's message must register as a distinct NEW entry, not a redelivery of S1's")
	assert.Equal(t, 2, tr.Count(), "both messages must be tracked independently")

	// Each queue's message keeps its own receipt handle.
	rh1, ok1 := tr.CurrentReceipt("s1-msg", "9:9")
	require.True(t, ok1)
	assert.Equal(t, "S1:9", rh1, "S1's message must never adopt S2's receipt handle")

	rh2, ok2 := tr.CurrentReceipt("s2-msg", "9:9")
	require.True(t, ok2)
	assert.Equal(t, "S2:9", rh2, "S2's message must never adopt S1's receipt handle")
}

func TestInFlightRemoveAndReap(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg := common.Message{ID: "msg_old"}
	im := common.NewInFlightMessage(&msg, "broker-old", "queue-a", "", "receipt-O")
	im.StartedAt = time.Now().Add(-time.Hour)
	im.LastSeenAt = im.StartedAt
	require.Equal(t, router.RegisterNew, tr.Register(im))
	assert.Equal(t, 1, tr.Count())

	reaped := tr.Reap(30*time.Minute, 0)
	assert.Equal(t, 1, reaped)
	assert.Equal(t, 0, tr.Count())
}

// TestInFlightReapSkipsRecentlyRedelivered: while the broker still holds a
// message it keeps redelivering it, refreshing LastSeenAt via the handle swap
// — the reaper must age on that, not on StartedAt, or a long-buffered message
// (slow ordered group) loses its entry and redeliveries duplicate again.
func TestInFlightReapSkipsRecentlyRedelivered(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg := common.Message{ID: "msg_buffered"}
	im := common.NewInFlightMessage(&msg, "broker-b", "queue-a", "", "receipt-1")
	im.StartedAt = time.Now().Add(-time.Hour)
	im.LastSeenAt = im.StartedAt
	require.Equal(t, router.RegisterNew, tr.Register(im))

	// A redelivery arrives (visibility lapsed) — swaps handle, refreshes age.
	redelivery := common.NewInFlightMessage(&msg, "broker-b", "queue-a", "", "receipt-2")
	require.Equal(t, router.RegisterRedelivery, tr.Register(redelivery))

	assert.Equal(t, 0, tr.Reap(30*time.Minute, 0), "recently-redelivered entry must not be reaped")
	assert.Equal(t, 1, tr.Count())
}

// TestInFlightReapEndsTheRetryExemption pins the FIRST of the two bugs that
// made an orphaned entry immortal: the reaper's Attempts>0 exemption was
// unconditional. It was justified by "the retry budget always ends in a
// release that removes the entry", which a drainer cancelled mid-retry never
// reaches — it parks the message and returns. The exemption must therefore
// expire with the retry that earned it.
//
// The ceiling is set far out here so it cannot be what does the reaping;
// this test is only about the exemption.
func TestInFlightReapEndsTheRetryExemption(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg := common.Message{ID: "msg_retrying"}
	im := common.NewInFlightMessage(&msg, "broker-r", "queue-a", "", "receipt-1")
	require.Equal(t, router.RegisterNew, tr.Register(im))
	tr.MarkRetrying(msg.ID, "broker-r")
	require.Equal(t, uint(1), im.Attempts)
	require.False(t, im.LastRetryAt.IsZero(), "MarkRetrying must stamp LastRetryAt")

	// A LIVE retry: idle bound long exceeded, but the attempt is recent, so
	// the entry is still owned and must survive.
	im.StartedAt = time.Now().Add(-time.Hour)
	im.LastSeenAt = time.Now().Add(-time.Hour)
	assert.Equal(t, 0, tr.Reap(30*time.Minute, 24*time.Hour),
		"a live in-pipeline retry keeps its entry")

	// The owner died between attempts: no new attempt for well past the
	// grace. The entry is now an orphan and must be reapable.
	im.LastRetryAt = time.Now().Add(-time.Hour)
	assert.Equal(t, 1, tr.Reap(30*time.Minute, 24*time.Hour),
		"a retry that stopped attempting is an orphan, not a live retry")
	assert.Equal(t, 0, tr.Count())
}

// TestInFlightReapCeilingBeatsRedeliveryRefresh pins the SECOND bug, and the
// nastier one: the idle bound is self-defeating. Every redelivery refreshes
// LastSeenAt — including the redeliveries Register drops as duplicates of
// this very entry — so an orphan resets its own idle clock forever while the
// message it keeps dropping is never delivered and never acked. On a FIFO
// queue that pins the head of a message group until broker retention.
//
// The absolute ceiling (measured on StartedAt, which nothing refreshes) is
// the only thing that can break the loop, so it must fire even when the
// retry exemption is live AND the idle clock was just refreshed.
func TestInFlightReapCeilingBeatsRedeliveryRefresh(t *testing.T) {
	tr := router.NewInFlightTracker()

	msg := common.Message{ID: "msg_orphan"}
	im := common.NewInFlightMessage(&msg, "broker-x", "queue-a", "", "receipt-1")
	require.Equal(t, router.RegisterNew, tr.Register(im))
	tr.MarkRetrying(msg.ID, "broker-x") // exemption live: LastRetryAt is now

	// The owning drainer is cancelled mid-retry and parks the message; from
	// here nothing will ever remove this entry. Time passes.
	im.StartedAt = time.Now().Add(-3 * time.Hour)

	// The broker keeps redelivering. Each copy is dropped as a duplicate and
	// refreshes the idle clock, so the idle bound can never fire.
	for range 3 {
		redelivery := common.NewInFlightMessage(&msg, "broker-x", "queue-a", "", "receipt-fresh")
		require.Equal(t, router.RegisterRedelivery, tr.Register(redelivery))
	}
	require.WithinDuration(t, time.Now(), im.LastSeenAt, time.Second,
		"the redeliveries must have refreshed the idle clock (the trap being tested)")

	assert.Equal(t, 1, tr.Reap(15*time.Minute, 2*time.Hour),
		"the absolute ceiling must reap an orphan the idle bound can never see")
	assert.Equal(t, 0, tr.Count())

	// The message is processable again: the next redelivery owns the pipeline
	// instead of being dropped into the void.
	assert.Equal(t, router.RegisterNew,
		tr.Register(common.NewInFlightMessage(&msg, "broker-x", "queue-a", "", "receipt-final")))
}

// TestInFlightEnsureTrackedBackstop covers the pool's process-time backstop:
// the route-time entry is recognised (no swap — the entry's handle may be
// fresher), a reaped entry is restored, and a foreign copy (same app id,
// different broker id) is rejected without touching the owner.
func TestInFlightEnsureTrackedBackstop(t *testing.T) {
	tr := router.NewInFlightTracker()
	msg := common.Message{ID: "app-1"}

	owner := common.NewInFlightMessage(&msg, "broker-1", "queue-a", "", "receipt-stale")
	require.Equal(t, router.RegisterNew, tr.Register(owner))
	// A redelivery freshened the owner's handle while it sat buffered.
	tr.Register(common.NewInFlightMessage(&msg, "broker-1", "queue-a", "", "receipt-fresh"))

	// First dispatch re-asserts with the ROUTE-time (stale) handle; the fresh
	// one must survive.
	same := common.NewInFlightMessage(&msg, "broker-1", "queue-a", "", "receipt-stale")
	assert.True(t, tr.EnsureTracked(same))
	assert.Equal(t, "receipt-fresh", owner.ReceiptHandle, "EnsureTracked must never regress the handle")

	// A foreign copy is rejected.
	foreign := common.NewInFlightMessage(&msg, "broker-2", "queue-a", "", "receipt-requeue")
	assert.False(t, tr.EnsureTracked(foreign))

	// Reaped entry → restored.
	tr.Remove(msg.ID, "broker-1")
	assert.True(t, tr.EnsureTracked(same))
	assert.Equal(t, 1, tr.Count())
}

// TestReapGraceOutlastsALongDelivery is a guard-rail on a constant that is
// easy to get wrong. A delivery may legitimately hold its worker for the
// mediator's full per-attempt timeout (15 minutes: the processing contract,
// matching Lambda's ceiling), recording no new attempt for the whole call. If
// the reaper's retry exemption expires inside that window it drops the tracker
// entry of a live delivery, and the next redelivery is admitted as a fresh
// copy — double-delivering a message that was succeeding.
func TestReapGraceOutlastsALongDelivery(t *testing.T) {
	attempt := router.DefaultMediatorConfig().Timeout

	tr := router.NewInFlightTracker()
	msg := common.Message{ID: "msg_slow"}
	im := common.NewInFlightMessage(&msg, "broker-s", "queue-a", "", "receipt-1")
	require.Equal(t, router.RegisterNew, tr.Register(im))
	tr.MarkRetrying(msg.ID, "broker-s")

	// Mid-call: one attempt in, and it has been running for the full contract.
	im.StartedAt = time.Now().Add(-attempt)
	im.LastRetryAt = time.Now().Add(-attempt)
	im.LastSeenAt = time.Now().Add(-attempt)

	// The idle bound is deliberately SHORTER than the delivery, and the ceiling
	// far longer, so the retry grace is the only thing that can save the entry.
	assert.Equal(t, 0, tr.Reap(5*time.Minute, 24*time.Hour),
		"a delivery still inside the mediator's own timeout must keep its entry")
	assert.Equal(t, 1, tr.Count())
}

// The already-tracked case (the norm: route time registered it) must not
// allocate a throwaway InFlightMessage.
func TestEnsureTrackedMessageAllocatesOnlyWhenInserting(t *testing.T) {
	tr := router.NewInFlightTracker()
	msg := common.Message{ID: "app-1"}
	require.Equal(t, router.RegisterNew, tr.Register(common.NewInFlightMessage(&msg, "b-1", "q", "", "rh")))

	allocs := testing.AllocsPerRun(100, func() {
		if !tr.EnsureTrackedMessage(&msg, "b-1", "q", "", "rh") {
			t.Fatal("tracked message rejected")
		}
	})
	assert.Zero(t, allocs, "tracked entry found: nothing should be allocated")

	assert.False(t, tr.EnsureTrackedMessage(&msg, "b-other", "q", "", "rh2"), "foreign copy rejected")

	fresh := common.Message{ID: "app-2"}
	assert.True(t, tr.EnsureTrackedMessage(&fresh, "b-2", "q", "", "rh"))
	assert.Equal(t, 2, tr.Count(), "missing entry is restored")
}

// TestInFlightCrossQueueIdenticalBrokerIDIsExternalRequeue pins that two
// copies of the same application MessageID arriving from DIFFERENT queues with
// the same bare BrokerMessageID (e.g. "1:1" on two NATS streams) are treated
// as an external requeue rather than a redelivery: the second copy's receipt
// handle must never overwrite the owner's, because the owner's ACK goes back
// to the first queue.
func TestInFlightCrossQueueIdenticalBrokerIDIsExternalRequeue(t *testing.T) {
	tr := router.NewInFlightTracker()
	msg := common.Message{ID: "app-cross-queue"}

	owner := common.NewInFlightMessage(&msg, "1:1", "S1/router", "", "S1:1")
	require.Equal(t, router.RegisterNew, tr.Register(owner))

	otherQueue := common.NewInFlightMessage(&msg, "1:1", "S2/router", "", "S2:1")
	assert.Equal(t, router.RegisterExternalRequeue, tr.Register(otherQueue),
		"same app message ID + same bare broker ID on a different queue must classify as RegisterExternalRequeue")
	assert.Equal(t, "S1:1", owner.ReceiptHandle,
		"cross-queue copy must not overwrite the owner's receipt handle")

	assert.False(t, tr.EnsureTracked(otherQueue),
		"EnsureTracked must reject a cross-queue copy with the same bare broker ID")
	assert.False(t, tr.EnsureTrackedMessage(&msg, "1:1", "S2/router", "", "S2:1"),
		"EnsureTrackedMessage must reject a cross-queue copy with the same bare broker ID")
	assert.True(t, tr.EnsureTrackedMessage(&msg, "1:1", "S1/router", "", "S1:1"),
		"EnsureTrackedMessage must still accept the owning queue's copy")
}
