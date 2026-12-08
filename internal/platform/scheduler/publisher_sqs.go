package scheduler

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/google/uuid"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	fcsqs "github.com/flowcatalyst/flowcatalyst-go/internal/queue/sqs"
)

// sqsCallTimeout bounds each SQS API call the publisher makes (every
// SendMessageBatch and CreateQueue). The SDK client has no timeout of its own,
// so a call on a stalled connection would hold the poller's claim open for ever.
// Mirrors the 25s the SQS consumers use. A var only so tests can shorten it.
var sqsCallTimeout = 25 * time.Second

// maxSQSBatchSize is SQS's hard cap on one SendMessageBatch — well below the
// poller's claim size, which is why publishing chunks.
const maxSQSBatchSize = 10

// maxSQSWaveConcurrency caps how many mutually group-disjoint SendMessageBatch
// calls one lane Publish may run in parallel within a single wave.
const maxSQSWaveConcurrency = 8

// maxDedupIDLength is SQS's hard cap on a MessageDeduplicationId.
const maxDedupIDLength = 128

// sqsSendClient is the slice of the SQS API this publisher uses, so tests can
// substitute one.
type sqsSendClient interface {
	SendMessageBatch(ctx context.Context, in *sqs.SendMessageBatchInput, optFns ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error)
	CreateQueue(ctx context.Context, in *sqs.CreateQueueInput, optFns ...func(*sqs.Options)) (*sqs.CreateQueueOutput, error)
}

// SQSDispatchPublisher publishes each claimed job to its client's SQS FIFO
// queue for its dispatch priority, creating the queue on first use.
//
// # Chunking and per-queue grouping
//
// The poller claims up to 100 jobs; SQS caps a batch at 10 and one call
// addresses a single queue. Publish partitions the claim-ordered batch into one
// ordered list per destination, then chunks each list. Two jobs bound for
// different queues have no ordering relationship to preserve in the first
// place, so grouping by destination is not a behavioural change; within one
// destination the single forward pass preserves claim order exactly.
//
// # No two jobs of one group ever share a chunk
//
// This is load-bearing, not defensive. The claim orders by message_group, so
// two jobs of a group are adjacent and would routinely land in the same chunk
// if chunks were cut from the claim in a straight line.
// SQS reports batch failures PER ENTRY: if the earlier of the two fails and the
// later succeeds, the later is durably QUEUED while the earlier reverts to
// PENDING and is published again afterwards — the group is now delivered out of
// order. Two rules together prevent it:
//
//  1. Chunks are built round-robin by group (see chunker): a chunk takes the
//     next unsent job of each group, so a group appears at most once per chunk
//     and its jobs go out in successive chunks, in claim order. Chunks of one
//     destination are sent sequentially. A group-less job uses its own job id
//     as its group, which nothing else shares, so group-less jobs still pack
//     fully, and a claim of N groups of M costs about N*M/10 calls rather than
//     one call per adjacent same-group pair.
//  2. A group that fails poisons its own later jobs for the rest of the call.
//     Any job whose group is already known to have failed is reported
//     unpublished without ever being sent. So a group is either delivered in
//     claim order, or truncated at its first failure with every later member
//     reverted alongside it — never reordered.
//
// # FIFO identifiers
//
// MessageGroupId is the job's message group, or its own job id when it has
// none: FIFO requires the field, and a singleton group imposes no ordering,
// which is exactly what a group-less job should have.
//
// MessageDeduplicationId is the job id plus a nonce generated fresh for every
// Publish call. That is the whole point rather than a formality: SQS FIFO drops
// a repeated dedup id within a five-minute window, and stale recovery reverts a
// stranded QUEUED job to PENDING for the ordinary path to publish again — a
// second, genuinely intended delivery. Reusing the job id would let the broker
// silently swallow it, stranding the job for good. The platform's own status
// and scheduled_for machinery stays the only deduplication authority; the
// broker-native id exists because FIFO demands one, and is deliberately unique
// per attempt so the broker can never deduplicate anything itself.
type SQSDispatchPublisher struct {
	client       sqsSendClient
	settings     dispatch.Settings
	destinations destinationResolver
}

// NewSQSDispatchPublisher builds a publisher against the SDK's default
// credential chain, in the region the settings resolved.
func NewSQSDispatchPublisher(ctx context.Context, settings dispatch.Settings, destinations destinationResolver) (*SQSDispatchPublisher, error) {
	httpClient := awshttp.NewBuildableClient().WithTransportOptions(func(tr *http.Transport) {
		// All dispatcher lanes (and wave-parallel chunks within each lane)
		// share this client against one regional SQS endpoint. The SDK default
		// of 10 idle connections per host churns TLS handshakes as soon as
		// concurrency exceeds 10.
		tr.MaxIdleConnsPerHost = 128
		tr.MaxIdleConns = 256
	})
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithHTTPClient(httpClient),
	}
	if settings.SQSRegion != "" {
		opts = append(opts, awsconfig.WithRegion(settings.SQSRegion))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("aws config: %w", err)
	}
	return &SQSDispatchPublisher{
		client:       fcsqs.NewClient(awsCfg),
		settings:     settings,
		destinations: destinations,
	}, nil
}

// Publish sends every item to its destination queue, returning the job ids it
// did not publish.
//
// Chunks within a wave have strictly disjoint MessageGroupIds, so they are sent
// in parallel (up to maxSQSWaveConcurrency) and the wave completes before the
// next wave begins — preserving both FIFO invariants (never two jobs of one
// group in a chunk, never sending job k+1 before job k succeeds). Independent
// destination queues whose group sets do not overlap also publish concurrently.
func (p *SQSDispatchPublisher) Publish(ctx context.Context, items []PublishItem) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}

	order, byQueue, unpublished, lastErr, disjointQueues := p.partition(ctx, items)

	// One nonce per Publish call, shared by every chunk: the same job
	// published on two different calls always gets two different dedup ids.
	nonce := uuid.NewString()

	if len(order) > 1 && disjointQueues {
		type queueResult struct {
			unpublished []string
			lastErr     error
		}
		results := make([]queueResult, len(order))
		sem := make(chan struct{}, maxSQSWaveConcurrency)
		var wg sync.WaitGroup
		for i, queueName := range order {
			wg.Add(1)
			go func(idx int, qName string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				failed := make(map[string]bool)
				u, err := p.publishQueue(ctx, qName, byQueue[qName], nonce, failed)
				results[idx] = queueResult{unpublished: u, lastErr: err}
			}(i, queueName)
		}
		wg.Wait()
		for _, r := range results {
			if len(r.unpublished) > 0 {
				unpublished = append(unpublished, r.unpublished...)
			}
			if r.lastErr != nil {
				lastErr = r.lastErr
			}
		}
	} else {
		// Scoped to this one call and shared across every destination and chunk
		// when a group spans multiple destinations.
		failedGroups := make(map[string]bool)
		for _, queueName := range order {
			u, err := p.publishQueue(ctx, queueName, byQueue[queueName], nonce, failedGroups)
			if len(u) > 0 {
				unpublished = append(unpublished, u...)
			}
			if err != nil {
				lastErr = err
			}
		}
	}

	if len(unpublished) > 0 {
		return unpublished, fmt.Errorf("sqs dispatch publish failed for %d of %d job(s): %w",
			len(unpublished), len(items), lastErr)
	}
	return nil, nil
}

// publishQueue sends one destination queue's items wave by wave, running
// mutually group-disjoint chunks within each wave concurrently.
func (p *SQSDispatchPublisher) publishQueue(ctx context.Context, queueName string, queued []PublishItem, nonce string, failedGroups map[string]bool) (unpublished []string, lastErr error) {
	c := newChunker(queued)
	for {
		wave := c.nextWave(failedGroups, &unpublished, maxSQSWaveConcurrency)
		if len(wave) == 0 {
			break // every group is sent or poisoned
		}
		if len(wave) == 1 {
			chunk := wave[0]
			failedIDs, err := p.sendChunk(ctx, queueName, chunk, nonce)
			if err != nil {
				lastErr = err
				for _, item := range chunk {
					unpublished = append(unpublished, item.JobID)
					failedGroups[groupIDFor(item)] = true
				}
				slog.Warn("sqs dispatch chunk failed; job(s) will revert to PENDING",
					"queue", queueName, "count", len(chunk), "err", err)
				continue
			}
			for _, item := range chunk {
				if failedIDs[item.JobID] {
					unpublished = append(unpublished, item.JobID)
					failedGroups[groupIDFor(item)] = true
				}
			}
			continue
		}

		type chunkResult struct {
			failedIDs map[string]bool
			err       error
		}
		results := make([]chunkResult, len(wave))
		var wg sync.WaitGroup
		wg.Add(len(wave))
		for i, chunk := range wave {
			go func(idx int, ch []PublishItem) {
				defer wg.Done()
				failedIDs, err := p.sendChunk(ctx, queueName, ch, nonce)
				results[idx] = chunkResult{failedIDs: failedIDs, err: err}
			}(i, chunk)
		}
		wg.Wait()

		for i, chunk := range wave {
			r := results[i]
			if r.err != nil {
				lastErr = r.err
				for _, item := range chunk {
					unpublished = append(unpublished, item.JobID)
					failedGroups[groupIDFor(item)] = true
				}
				slog.Warn("sqs dispatch chunk failed; job(s) will revert to PENDING",
					"queue", queueName, "count", len(chunk), "err", r.err)
				continue
			}
			for _, item := range chunk {
				if r.failedIDs[item.JobID] {
					unpublished = append(unpublished, item.JobID)
					failedGroups[groupIDFor(item)] = true
				}
			}
		}
	}
	return unpublished, lastErr
}

// partition groups the batch by destination queue, preserving claim order
// within each. An item whose destination cannot be composed is reported
// unpublished rather than failing the whole batch. disjointQueues reports
// whether no message group spans more than one destination queue.
func (p *SQSDispatchPublisher) partition(ctx context.Context, items []PublishItem) (order []string, byQueue map[string][]PublishItem, unpublished []string, lastErr error, disjointQueues bool) {
	byQueue = make(map[string][]PublishItem)
	groupOwner := make(map[string]string, len(items))
	disjointQueues = true
	for _, item := range items {
		name, err := p.destinations.Destination(ctx, item)
		if err != nil {
			lastErr = err
			unpublished = append(unpublished, item.JobID)
			slog.Warn("could not resolve a dispatch destination; job will revert to PENDING",
				"job_id", item.JobID, "err", err)
			continue
		}
		if _, seen := byQueue[name]; !seen {
			order = append(order, name)
		}
		byQueue[name] = append(byQueue[name], item)
		if disjointQueues {
			gid := groupIDFor(item)
			if prev, ok := groupOwner[gid]; ok && prev != name {
				disjointQueues = false
			} else {
				groupOwner[gid] = name
			}
		}
	}
	return order, byQueue, unpublished, lastErr, disjointQueues
}

// groupQueue is one group's not-yet-sent jobs, in claim order.
type groupQueue struct {
	id    string
	items []PublishItem
}

// chunker builds one destination's chunks by round-robin over its groups.
type chunker struct {
	groups []*groupQueue // groups with unsent jobs, in order of first appearance
	cursor int           // where the next chunk resumes the round-robin
}

// newChunker splits one destination's claim-ordered jobs into per-group queues.
// A group-less job is its own singleton group (its job id).
func newChunker(queued []PublishItem) *chunker {
	c := &chunker{}
	index := make(map[string]*groupQueue)
	for _, item := range queued {
		id := groupIDFor(item)
		g, ok := index[id]
		if !ok {
			g = &groupQueue{id: id}
			index[id] = g
			c.groups = append(c.groups, g)
		}
		g.items = append(g.items, item)
	}
	return c
}

// next builds the next chunk: the next unsent job of each group, one group after
// another round-robin from where the previous chunk stopped, up to the SQS cap.
// A group therefore appears at most once per chunk and its jobs appear in
// successive chunks in their original order — chunks of a destination are sent
// sequentially by the caller — while chunks stay full however the claim's
// groups are distributed (ten groups of ten cost ten calls, not ninety-one).
// A group already known to have failed is never sent again: its remaining jobs
// are appended to unpublished here, unsent, and it drops out. Returns an empty
// chunk only when no group has jobs left.
func (c *chunker) next(failedGroups map[string]bool, unpublished *[]string) []PublishItem {
	chunk := make([]PublishItem, 0, maxSQSBatchSize)
	inChunk := make(map[string]bool, maxSQSBatchSize)
	for len(chunk) < maxSQSBatchSize && len(c.groups) > 0 {
		if c.cursor >= len(c.groups) {
			c.cursor = 0
		}
		g := c.groups[c.cursor]
		if failedGroups[g.id] {
			// Never sent at all: it reverts alongside the sibling that
			// actually failed, keeping the group's relative order rather than
			// racing a later publish against whatever a real send might do.
			for _, item := range g.items {
				*unpublished = append(*unpublished, item.JobID)
			}
			c.remove(c.cursor)
			continue
		}
		if inChunk[g.id] {
			break // wrapped all the way round: every remaining group is in this chunk
		}
		chunk = append(chunk, g.items[0])
		inChunk[g.id] = true
		g.items = g.items[1:]
		if len(g.items) == 0 {
			c.remove(c.cursor)
		} else {
			c.cursor++
		}
	}
	return chunk
}

// nextWave returns up to maxChunks mutually group-disjoint chunks that can be
// sent in parallel without reordering any group and without under-packing: a
// subsequent chunk is added to the wave only if there are enough disjoint
// groups left to fill a full maxSQSBatchSize chunk, or if every remaining group
// is disjoint from the wave (draining the final remainder).
func (c *chunker) nextWave(failedGroups map[string]bool, unpublished *[]string, maxChunks int) [][]PublishItem {
	first := c.next(failedGroups, unpublished)
	if len(first) == 0 {
		return nil
	}
	wave := [][]PublishItem{first}
	if maxChunks <= 1 || len(c.groups) == 0 {
		return wave
	}
	waveGroups := make(map[string]bool, len(first)*2)
	for _, item := range first {
		waveGroups[groupIDFor(item)] = true
	}
	for len(wave) < maxChunks && len(c.groups) > 0 {
		disjoint := 0
		anyWaveLeft := false
		for i := 0; i < len(c.groups); {
			g := c.groups[i]
			if failedGroups[g.id] {
				for _, item := range g.items {
					*unpublished = append(*unpublished, item.JobID)
				}
				c.remove(i)
				if i < c.cursor {
					c.cursor--
				}
				continue
			}
			if waveGroups[g.id] {
				anyWaveLeft = true
			} else {
				disjoint++
			}
			i++
		}
		if disjoint == 0 || (disjoint < maxSQSBatchSize && anyWaveLeft) {
			break
		}
		chunk := c.nextDisjoint(waveGroups)
		if len(chunk) == 0 {
			break
		}
		wave = append(wave, chunk)
	}
	return wave
}

// nextDisjoint takes up to maxSQSBatchSize jobs from groups not in waveGroups,
// advancing cursor round-robin and marking each taken group in waveGroups.
func (c *chunker) nextDisjoint(waveGroups map[string]bool) []PublishItem {
	chunk := make([]PublishItem, 0, maxSQSBatchSize)
	visited := 0
	for len(chunk) < maxSQSBatchSize && len(c.groups) > 0 && visited < len(c.groups) {
		if c.cursor >= len(c.groups) {
			c.cursor = 0
		}
		g := c.groups[c.cursor]
		if waveGroups[g.id] {
			c.cursor++
			visited++
			continue
		}
		chunk = append(chunk, g.items[0])
		waveGroups[g.id] = true
		g.items = g.items[1:]
		if len(g.items) == 0 {
			c.remove(c.cursor)
		} else {
			c.cursor++
			visited++
		}
	}
	return chunk
}

// remove drops the group at i; the cursor then already points at its successor.
func (c *chunker) remove(i int) {
	c.groups = append(c.groups[:i], c.groups[i+1:]...)
}

// sendChunk sends one chunk to one queue, creating the queue and retrying once
// when it does not exist yet. Returns the job ids SQS itself reported failed.
func (p *SQSDispatchPublisher) sendChunk(ctx context.Context, queueName string, chunk []PublishItem, nonce string) (map[string]bool, error) {
	queueURL := p.settings.QueueURIFor(queueName)
	entries := make([]sqstypes.SendMessageBatchRequestEntry, 0, len(chunk))
	for _, item := range chunk {
		body, err := json.Marshal(item.Message)
		if err != nil {
			return nil, fmt.Errorf("marshal dispatch message %q: %w", item.JobID, err)
		}
		entries = append(entries, sqstypes.SendMessageBatchRequestEntry{
			Id:                     aws.String(item.JobID),
			MessageBody:            aws.String(string(body)),
			MessageGroupId:         aws.String(groupIDFor(item)),
			MessageDeduplicationId: aws.String(dedupID(item.JobID, nonce)),
		})
	}
	in := &sqs.SendMessageBatchInput{QueueUrl: aws.String(queueURL), Entries: entries}

	out, err := p.sendBatch(ctx, in)
	if err != nil {
		if !isQueueMissing(err) {
			return nil, err
		}
		if cerr := p.createQueue(ctx, queueName); cerr != nil {
			return nil, cerr
		}
		// The same request, with the same dedup ids: the first attempt never
		// reached a queue that could have deduplicated anything, so this is
		// still the one publish attempt, not a second.
		out, err = p.sendBatch(ctx, in)
		if err != nil {
			return nil, err
		}
	}
	failed := make(map[string]bool, len(out.Failed))
	for _, f := range out.Failed {
		if f.Id != nil {
			failed[*f.Id] = true
		}
	}
	return failed, nil
}

// sendBatch is one SendMessageBatch call under its own deadline.
func (p *SQSDispatchPublisher) sendBatch(ctx context.Context, in *sqs.SendMessageBatchInput) (*sqs.SendMessageBatchOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, sqsCallTimeout)
	defer cancel()
	return p.client.SendMessageBatch(ctx, in)
}

// createQueue creates the FIFO queue. Content-based deduplication is OFF: this
// publisher always supplies its own dedup id, and content hashing could not see
// the per-attempt nonce that makes a genuine re-publish work.
func (p *SQSDispatchPublisher) createQueue(ctx context.Context, queueName string) error {
	ctx, cancel := context.WithTimeout(ctx, sqsCallTimeout)
	defer cancel()
	_, err := p.client.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(queueName),
		Attributes: map[string]string{
			string(sqstypes.QueueAttributeNameFifoQueue):                 "true",
			string(sqstypes.QueueAttributeNameContentBasedDeduplication): "false",
		},
	})
	if err != nil {
		// Another instance (or another chunk of this same call) created it
		// between our failed send and here. The queue exists now, which is all
		// this promises.
		if _, ok := errors.AsType[*sqstypes.QueueNameExists](err); ok {
			return nil
		}
		return fmt.Errorf("create dispatch queue %q: %w", queueName, err)
	}
	slog.Info("created dispatch queue on first publish", "queue", queueName)
	return nil
}

// isQueueMissing reports whether err is SQS's "that queue does not exist".
func isQueueMissing(err error) bool {
	var missing *sqstypes.QueueDoesNotExist
	return errors.As(err, &missing)
}

// groupIDFor is the FIFO MessageGroupId: the job's own message group, or its
// job id when it has none.
func groupIDFor(item PublishItem) string {
	if item.Message.MessageGroupID != nil && *item.Message.MessageGroupID != "" {
		return *item.Message.MessageGroupID
	}
	return item.JobID
}

// dedupID is the job id plus this call's nonce — never the bare job id. See the
// type's doc for why that distinction is the point.
func dedupID(jobID, nonce string) string {
	id := jobID + ":" + nonce
	// Defensive: a TSID job id plus a UUID nonce never approaches the limit,
	// but a future id scheme must not silently produce an invalid request.
	if len(id) > maxDedupIDLength {
		return id[:maxDedupIDLength]
	}
	return id
}
