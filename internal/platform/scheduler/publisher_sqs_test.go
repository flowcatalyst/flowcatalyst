package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
)

// fakeSQS records every send and can be told to fail specific entries.
type fakeSQS struct {
	mu      sync.Mutex
	sends   []*sqs.SendMessageBatchInput
	created []string
	// failIDs are entry ids SQS reports as failed, per send.
	failIDs map[string]bool
	// missingUntilCreated makes the first send to each queue fail with
	// QueueDoesNotExist until CreateQueue is called for it.
	missingUntilCreated map[string]bool
	// sendErr, when set, fails every send outright.
	sendErr error
}

func (f *fakeSQS) SendMessageBatch(_ context.Context, in *sqs.SendMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, in)
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	if f.missingUntilCreated[*in.QueueUrl] {
		return nil, &sqstypes.QueueDoesNotExist{}
	}
	out := &sqs.SendMessageBatchOutput{}
	for _, e := range in.Entries {
		if f.failIDs[*e.Id] {
			out.Failed = append(out.Failed, sqstypes.BatchResultErrorEntry{Id: e.Id})
			continue
		}
		out.Successful = append(out.Successful, sqstypes.SendMessageBatchResultEntry{Id: e.Id})
	}
	return out, nil
}

func (f *fakeSQS) CreateQueue(_ context.Context, in *sqs.CreateQueueInput, _ ...func(*sqs.Options)) (*sqs.CreateQueueOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, *in.QueueName)
	for url := range f.missingUntilCreated {
		if strings.HasSuffix(url, "/"+*in.QueueName) {
			f.missingUntilCreated[url] = false
		}
	}
	return &sqs.CreateQueueOutput{}, nil
}

// stubDestinations routes by the item's client id, so a test can put jobs on
// different queues without a database behind the real resolver.
type stubDestinations struct {
	byClient map[string]string
	err      map[string]error
}

func (s stubDestinations) Destination(_ context.Context, item PublishItem) (string, error) {
	if err := s.err[item.JobID]; err != nil {
		return "", err
	}
	if name, ok := s.byClient[item.ClientID]; ok {
		return name, nil
	}
	return "FC-test-platform-DEFAULT.fifo", nil
}

func testSQSPublisher(client sqsSendClient, dest destinationResolver) *SQSDispatchPublisher {
	return &SQSDispatchPublisher{
		client: client,
		settings: dispatch.Settings{
			SQS: true, Prefix: "FC-test", SQSAccountID: "123456789012", SQSRegion: "eu-west-1",
		},
		destinations: dest,
	}
}

// item builds a claimed job bound for group (empty = group-less).
func item(jobID, clientID, group string) PublishItem {
	m := common.Message{ID: jobID}
	if group != "" {
		g := group
		m.MessageGroupID = &g
	}
	return PublishItem{JobID: jobID, ClientID: clientID, Message: m}
}

func entryIDs(in *sqs.SendMessageBatchInput) []string {
	ids := make([]string, 0, len(in.Entries))
	for _, e := range in.Entries {
		ids = append(ids, *e.Id)
	}
	return ids
}

func TestSQSPublish_ChunksAtTenAndPartitionsByQueue(t *testing.T) {
	f := &fakeSQS{}
	dest := stubDestinations{byClient: map[string]string{
		"acme":   "FC-test-acme-DEFAULT.fifo",
		"globex": "FC-test-globex-DEFAULT.fifo",
	}}
	p := testSQSPublisher(f, dest)

	// 12 group-less acme jobs (so they pack fully) + 1 globex job.
	var items []PublishItem
	for i := range 12 {
		items = append(items, item(string(rune('a'+i)), "acme", ""))
	}
	items = append(items, item("z", "globex", ""))

	unpublished, err := p.Publish(context.Background(), items)
	if err != nil || unpublished != nil {
		t.Fatalf("Publish = %v, %v; want a clean run", unpublished, err)
	}
	if len(f.sends) != 3 {
		t.Fatalf("sends = %d, want 3 (10 + 2 for acme, 1 for globex)", len(f.sends))
	}
	const (
		acmeURL   = "https://sqs.eu-west-1.amazonaws.com/123456789012/FC-test-acme-DEFAULT.fifo"
		globexURL = "https://sqs.eu-west-1.amazonaws.com/123456789012/FC-test-globex-DEFAULT.fifo"
	)
	var acmeSizes []int
	var acmeFull *sqs.SendMessageBatchInput
	var globexSends int
	for _, s := range f.sends {
		switch *s.QueueUrl {
		case acmeURL:
			acmeSizes = append(acmeSizes, len(s.Entries))
			if len(s.Entries) == 10 {
				acmeFull = s
			}
		case globexURL:
			globexSends++
			if len(s.Entries) != 1 || *s.Entries[0].Id != "z" {
				t.Errorf("globex send = %v, want [z]", entryIDs(s))
			}
		default:
			t.Errorf("unexpected queue URL %q", *s.QueueUrl)
		}
	}
	slices.Sort(acmeSizes)
	if !slices.Equal(acmeSizes, []int{2, 10}) {
		t.Errorf("acme chunk sizes = %v, want [2 10]", acmeSizes)
	}
	if globexSends != 1 {
		t.Errorf("globex sends = %d, want 1", globexSends)
	}
	// Claim order is preserved within the full chunk.
	if acmeFull == nil {
		t.Fatalf("missing full acme chunk of 10")
	}
	if got := entryIDs(acmeFull); got[0] != "a" || got[9] != "j" {
		t.Errorf("full chunk = %v, want claim order a..j", got)
	}
}

// Two jobs of one message group must never share a SendMessageBatch call: SQS
// reports failures per entry, so an earlier failure with a later success would
// deliver the group out of order.
func TestSQSPublish_NeverTwoOfOneGroupInAChunk(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})

	items := []PublishItem{
		item("j1", "acme", "g1"),
		item("j2", "acme", "g1"),
		item("j3", "acme", "g1"),
	}
	if _, err := p.Publish(context.Background(), items); err != nil {
		t.Fatalf("Publish errored: %v", err)
	}
	if len(f.sends) != 3 {
		t.Fatalf("sends = %d, want one per group member", len(f.sends))
	}
	for i, s := range f.sends {
		if len(s.Entries) != 1 {
			t.Errorf("send %d carried %d entries, want 1", i, len(s.Entries))
		}
	}
}

// A group-less job is its own group, so group-less jobs still pack fully — and
// each gets a MessageGroupId, which FIFO requires.
func TestSQSPublish_GrouplessJobsUseTheirOwnJobIDAsGroup(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})

	items := []PublishItem{item("j1", "acme", ""), item("j2", "acme", "")}
	if _, err := p.Publish(context.Background(), items); err != nil {
		t.Fatalf("Publish errored: %v", err)
	}
	if len(f.sends) != 1 {
		t.Fatalf("sends = %d, want group-less jobs to pack into one chunk", len(f.sends))
	}
	for _, e := range f.sends[0].Entries {
		if e.MessageGroupId == nil || *e.MessageGroupId != *e.Id {
			t.Errorf("entry %q group = %v, want its own job id", *e.Id, e.MessageGroupId)
		}
	}
}

// Ruling R2: the dedup id is never the bare job id, and never repeats across
// calls — otherwise SQS silently drops a stale-recovery re-publish inside its
// five-minute dedup window, stranding the job for good.
func TestSQSPublish_DedupIDIsUniquePerPublishCall(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})

	items := []PublishItem{item("j1", "acme", "")}
	if _, err := p.Publish(context.Background(), items); err != nil {
		t.Fatalf("first Publish errored: %v", err)
	}
	if _, err := p.Publish(context.Background(), items); err != nil {
		t.Fatalf("second Publish errored: %v", err)
	}
	first := *f.sends[0].Entries[0].MessageDeduplicationId
	second := *f.sends[1].Entries[0].MessageDeduplicationId
	if first == "j1" || second == "j1" {
		t.Fatal("dedup id is the bare job id; a re-publish would be silently dropped")
	}
	if !strings.HasPrefix(first, "j1:") {
		t.Errorf("dedup id = %q, want it to start with the job id", first)
	}
	if first == second {
		t.Error("the same job got the same dedup id on two publish calls")
	}
}

// The queue is created on first use, and the SAME request is retried with the
// SAME dedup ids: the first attempt never reached a queue that could have
// deduplicated anything, so it is still one publish attempt.
func TestSQSPublish_CreatesQueueLazilyAndRetriesOnce(t *testing.T) {
	url := "https://sqs.eu-west-1.amazonaws.com/123456789012/FC-test-platform-DEFAULT.fifo"
	f := &fakeSQS{missingUntilCreated: map[string]bool{url: true}}
	p := testSQSPublisher(f, stubDestinations{})

	unpublished, err := p.Publish(context.Background(), []PublishItem{item("j1", "", "")})
	if err != nil || unpublished != nil {
		t.Fatalf("Publish = %v, %v; want success after the lazy create", unpublished, err)
	}
	if len(f.created) != 1 || f.created[0] != "FC-test-platform-DEFAULT.fifo" {
		t.Fatalf("created = %v, want the missing queue created once", f.created)
	}
	if len(f.sends) != 2 {
		t.Fatalf("sends = %d, want the original send plus one retry", len(f.sends))
	}
	if *f.sends[0].Entries[0].MessageDeduplicationId != *f.sends[1].Entries[0].MessageDeduplicationId {
		t.Error("the retry used a fresh dedup id; it is the same attempt and must reuse it")
	}
}

// Ruling O2: only the jobs SQS actually rejected revert. Reverting the whole
// batch would republish jobs the broker accepted, delivering them twice.
func TestSQSPublish_RevertsOnlyTheFailedEntries(t *testing.T) {
	f := &fakeSQS{failIDs: map[string]bool{"j2": true}}
	p := testSQSPublisher(f, stubDestinations{})

	items := []PublishItem{item("j1", "", ""), item("j2", "", ""), item("j3", "", "")}
	unpublished, err := p.Publish(context.Background(), items)
	if err == nil {
		t.Fatal("Publish succeeded, want an error reporting the partial failure")
	}
	if len(unpublished) != 1 || unpublished[0] != "j2" {
		t.Errorf("unpublished = %v, want exactly the rejected job", unpublished)
	}
}

// A failed group poisons its own later jobs: they are reported unpublished
// WITHOUT being sent, so the group reverts together and keeps its order.
func TestSQSPublish_FailedGroupPoisonsItsLaterJobs(t *testing.T) {
	f := &fakeSQS{failIDs: map[string]bool{"j1": true}}
	p := testSQSPublisher(f, stubDestinations{})

	// Same group: rule 1 puts them in separate chunks, so j2 is only
	// considered after j1's failure is known.
	items := []PublishItem{item("j1", "", "g1"), item("j2", "", "g1"), item("other", "", "g2")}
	unpublished, err := p.Publish(context.Background(), items)
	if err == nil {
		t.Fatal("Publish succeeded, want an error")
	}
	want := map[string]bool{"j1": true, "j2": true}
	if len(unpublished) != 2 || !want[unpublished[0]] || !want[unpublished[1]] {
		t.Fatalf("unpublished = %v, want the failed job and its poisoned sibling", unpublished)
	}
	// j2 must never have reached SQS.
	for _, s := range f.sends {
		for _, id := range entryIDs(s) {
			if id == "j2" {
				t.Error("j2 was sent after its group had already failed; the group can now arrive out of order")
			}
		}
	}
	// An unrelated group is unaffected.
	var sentOther bool
	for _, s := range f.sends {
		for _, id := range entryIDs(s) {
			if id == "other" {
				sentOther = true
			}
		}
	}
	if !sentOther {
		t.Error("an unrelated group was stranded by another group's failure")
	}
}

// A chunk that throws marks its own jobs unpublished, and every other
// destination is still attempted: one client's broken queue must not strand
// every other client's jobs in the same claimed batch.
func TestSQSPublish_ChunkErrorDoesNotAbandonOtherQueues(t *testing.T) {
	f := &fakeSQS{sendErr: errors.New("throttled")}
	p := testSQSPublisher(f, stubDestinations{byClient: map[string]string{
		"acme":   "FC-test-acme-DEFAULT.fifo",
		"globex": "FC-test-globex-DEFAULT.fifo",
	}})

	items := []PublishItem{item("j1", "acme", ""), item("j2", "globex", "")}
	unpublished, err := p.Publish(context.Background(), items)
	if err == nil {
		t.Fatal("Publish succeeded, want the send failure reported")
	}
	if len(unpublished) != 2 {
		t.Errorf("unpublished = %v, want both jobs", unpublished)
	}
	if len(f.sends) != 2 {
		t.Errorf("sends = %d, want the second queue attempted despite the first failing", len(f.sends))
	}
}

// A destination that cannot be composed (an over-long tenant, say) costs that
// job alone, not the batch.
func TestSQSPublish_UnresolvableDestinationCostsOnlyThatJob(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{err: map[string]error{"bad": errors.New("name too long")}})

	items := []PublishItem{item("good", "", ""), item("bad", "", "")}
	unpublished, err := p.Publish(context.Background(), items)
	if err == nil {
		t.Fatal("Publish succeeded, want the unresolvable job reported")
	}
	if len(unpublished) != 1 || unpublished[0] != "bad" {
		t.Errorf("unpublished = %v, want only the unresolvable job", unpublished)
	}
	if len(f.sends) != 1 || len(f.sends[0].Entries) != 1 {
		t.Errorf("the resolvable job was not published on its own")
	}
}

// blockingSQS never answers a send; it returns only when its context ends.
type blockingSQS struct{ fakeSQS }

func (b *blockingSQS) SendMessageBatch(ctx context.Context, _ *sqs.SendMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A send on a stalled connection is released by its own per-call deadline, and
// the jobs come back unpublished (so the claim is left PENDING) instead of
// holding the poller for ever.
func TestSQSPublish_StalledSendIsReleasedByThePerCallDeadline(t *testing.T) {
	old := sqsCallTimeout
	sqsCallTimeout = 100 * time.Millisecond
	defer func() { sqsCallTimeout = old }()

	p := testSQSPublisher(&blockingSQS{}, stubDestinations{})
	done := make(chan struct{})
	var unpublished []string
	var err error
	go func() {
		defer close(done)
		unpublished, err = p.Publish(context.Background(), []PublishItem{item("j1", "", ""), item("j2", "", "")})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Publish was not released by the per-call deadline")
	}
	if err == nil || len(unpublished) != 2 {
		t.Errorf("Publish = %v, %v; want both jobs unpublished with an error", unpublished, err)
	}
}

// groupedItems builds groups*per claim-ordered jobs the way the claim sorts
// them: all of group 0, then all of group 1, ... Job ids are "g<G>-<N>".
func groupedItems(groups, per int) []PublishItem {
	var items []PublishItem
	for g := range groups {
		for n := range per {
			items = append(items, item(fmt.Sprintf("g%02d-%02d", g, n), "", fmt.Sprintf("grp%02d", g)))
		}
	}
	return items
}

// assertChunkInvariants checks every send: at most 10 entries, no group twice
// in one send, and each group's jobs spread over successive sends in order.
func assertChunkInvariants(t *testing.T, sends []*sqs.SendMessageBatchInput) {
	t.Helper()
	nextSeq := map[string]int{} // group -> next expected job number
	for i, s := range sends {
		if len(s.Entries) > maxSQSBatchSize {
			t.Errorf("send %d has %d entries, over the SQS cap", i, len(s.Entries))
		}
		seen := map[string]bool{}
		for _, e := range s.Entries {
			g := *e.MessageGroupId
			if seen[g] {
				t.Errorf("send %d carries group %q twice", i, g)
			}
			seen[g] = true
			var num int
			if _, err := fmt.Sscanf((*e.Id)[strings.LastIndex(*e.Id, "-")+1:], "%d", &num); err == nil && strings.HasPrefix(*e.Id, "g") {
				if num != nextSeq[g] {
					t.Errorf("group %q job %q sent out of order (want #%d)", g, *e.Id, nextSeq[g])
				}
				nextSeq[g]++
			}
		}
	}
}

// Ten groups of ten used to cost ~91 calls (a chunk closed whenever the next
// job's group was already in it); round-robin packs them into exactly ten full
// chunks.
func TestSQSPublish_TenGroupsOfTenPackIntoTenFullChunks(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})
	unpublished, err := p.Publish(context.Background(), groupedItems(10, 10))
	if err != nil || unpublished != nil {
		t.Fatalf("Publish = %v, %v", unpublished, err)
	}
	if len(f.sends) != 10 {
		t.Fatalf("sends = %d, want 10", len(f.sends))
	}
	for i, s := range f.sends {
		if len(s.Entries) != 10 {
			t.Errorf("send %d has %d entries, want a full chunk of 10", i, len(s.Entries))
		}
	}
	assertChunkInvariants(t, f.sends)
}

// One group cannot batch with itself: 25 jobs are 25 calls of one.
func TestSQSPublish_OneGroupOf25IsTwentyFiveChunksOfOne(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})
	if _, err := p.Publish(context.Background(), groupedItems(1, 25)); err != nil {
		t.Fatalf("Publish errored: %v", err)
	}
	if len(f.sends) != 25 {
		t.Fatalf("sends = %d, want 25", len(f.sends))
	}
	for i, s := range f.sends {
		if len(s.Entries) != 1 {
			t.Errorf("send %d has %d entries, want 1", i, len(s.Entries))
		}
	}
	assertChunkInvariants(t, f.sends)
}

// More groups than one chunk holds: the round-robin carries on across chunks,
// so chunks stay full (12 groups of 2 = 24 jobs = 10 + 10 + 4, not 12 + 12).
func TestSQSPublish_MoreGroupsThanAChunkStaysPacked(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})
	if _, err := p.Publish(context.Background(), groupedItems(12, 2)); err != nil {
		t.Fatalf("Publish errored: %v", err)
	}
	if len(f.sends) != 3 || len(f.sends[0].Entries) != 10 || len(f.sends[1].Entries) != 10 || len(f.sends[2].Entries) != 4 {
		var shape []int
		for _, s := range f.sends {
			shape = append(shape, len(s.Entries))
		}
		t.Fatalf("chunk shape = %v, want [10 10 4]", shape)
	}
	assertChunkInvariants(t, f.sends)
}

// Grouped jobs and group-less jobs together: the group-less ones pack freely
// into the chunks the group's successive jobs leave room in.
func TestSQSPublish_MixedGroupedAndUngrouped(t *testing.T) {
	f := &fakeSQS{}
	p := testSQSPublisher(f, stubDestinations{})
	items := groupedItems(1, 3) // grp00 x3, claim-sorted first
	for i := range 5 {
		items = append(items, item(fmt.Sprintf("u%d", i), "", "")) // NULL groups sort last
	}
	if _, err := p.Publish(context.Background(), items); err != nil {
		t.Fatalf("Publish errored: %v", err)
	}
	if len(f.sends) != 3 {
		t.Fatalf("sends = %d, want 3 (the group's three jobs one per chunk)", len(f.sends))
	}
	if got := len(f.sends[0].Entries); got != 6 {
		t.Errorf("first chunk = %d entries, want group job #0 plus all 5 group-less jobs", got)
	}
	sent := map[string]int{}
	for _, s := range f.sends {
		for _, id := range entryIDs(s) {
			sent[id]++
		}
	}
	if len(sent) != 8 {
		t.Errorf("sent %d distinct jobs, want 8", len(sent))
	}
	assertChunkInvariants(t, f.sends)
}

// A failed group still poisons its later jobs under round-robin packing, and an
// unrelated group is unaffected.
func TestSQSPublish_PoisoningSkipsAFailedGroupsLaterJobsWhenPacked(t *testing.T) {
	f := &fakeSQS{failIDs: map[string]bool{"g00-00": true}}
	p := testSQSPublisher(f, stubDestinations{})
	unpublished, err := p.Publish(context.Background(), groupedItems(2, 3))
	if err == nil {
		t.Fatal("Publish succeeded, want an error")
	}
	want := map[string]bool{"g00-00": true, "g00-01": true, "g00-02": true}
	if len(unpublished) != 3 {
		t.Fatalf("unpublished = %v, want the failed job and its two later jobs", unpublished)
	}
	for _, id := range unpublished {
		if !want[id] {
			t.Errorf("unexpected unpublished job %q", id)
		}
	}
	sent := map[string]bool{}
	for _, s := range f.sends {
		for _, id := range entryIDs(s) {
			sent[id] = true
		}
	}
	for _, id := range []string{"g00-01", "g00-02"} {
		if sent[id] {
			t.Errorf("%s was sent after its group had failed", id)
		}
	}
	for _, id := range []string{"g01-00", "g01-01", "g01-02"} {
		if !sent[id] {
			t.Errorf("%s of the unrelated group was not sent", id)
		}
	}
}

// barrierSQS verifies that disjoint chunks in a wave actually run concurrently:
// it waits until `need` sends are in flight simultaneously before releasing.
type barrierSQS struct {
	mu       sync.Mutex
	inFlight int
	maxSeen  int
	need     int
	release  chan struct{}
	once     sync.Once
	sends    []*sqs.SendMessageBatchInput
}

func (b *barrierSQS) SendMessageBatch(ctx context.Context, in *sqs.SendMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error) {
	b.mu.Lock()
	b.inFlight++
	if b.inFlight > b.maxSeen {
		b.maxSeen = b.inFlight
	}
	b.sends = append(b.sends, in)
	if b.inFlight >= b.need {
		b.once.Do(func() { close(b.release) })
	}
	b.mu.Unlock()

	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	b.mu.Lock()
	b.inFlight--
	b.mu.Unlock()

	out := &sqs.SendMessageBatchOutput{}
	for _, e := range in.Entries {
		out.Successful = append(out.Successful, sqstypes.SendMessageBatchResultEntry{Id: e.Id})
	}
	return out, nil
}

func (b *barrierSQS) CreateQueue(context.Context, *sqs.CreateQueueInput, ...func(*sqs.Options)) (*sqs.CreateQueueOutput, error) {
	return &sqs.CreateQueueOutput{}, nil
}

func TestSQSPublish_DisjointChunksRunConcurrentlyWithinWave(t *testing.T) {
	b := &barrierSQS{need: 2, release: make(chan struct{})}
	p := testSQSPublisher(b, stubDestinations{})

	// 20 groups x 2 jobs = 2 full chunks of 10 in wave 0 (concurrent), then 2 in wave 1.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	unpublished, err := p.Publish(ctx, groupedItems(20, 2))
	if err != nil || unpublished != nil {
		t.Fatalf("Publish = %v, %v", unpublished, err)
	}
	if b.maxSeen < 2 {
		t.Fatalf("max concurrent sends = %d, want >= 2", b.maxSeen)
	}
	if len(b.sends) != 4 {
		t.Fatalf("total sends = %d, want 4", len(b.sends))
	}
	assertChunkInvariants(t, b.sends)
}
