package streamdispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Subscription is the cached projection of a subscription that makes jobs
// (MatchingSubscriptions), needed for in-process STREAM fan-out.
type Subscription struct {
	ID                string
	ClientID          *string
	ApplicationCode   *string
	Target            string
	Mode              common.DispatchMode
	DataOnly          bool
	ConnectionID      *string
	DispatchPoolID    *string
	ServiceAccountID  *string
	MaxRetries        int32
	TimeoutSeconds    int32
	Sequence          int32
	Queue             *string
	DelaySeconds      int32
	MaxAgeSeconds     int32
	EventTypePatterns []string
}

func (s *Subscription) matchesEventType(code string) bool {
	for _, p := range s.EventTypePatterns {
		if common.MatchEventTypePattern(p, code) {
			return true
		}
	}
	return false
}

func (s *Subscription) matchesClient(eventClient *string) bool {
	if s.ClientID == nil {
		return true
	}
	if eventClient == nil {
		return false
	}
	return *s.ClientID == *eventClient
}

// Provider supplies the cached metadata STREAM fan-out consults. All methods
// are expected to be backed by short-TTL caches (default 5s) so per-event
// ingest incurs zero Postgres queries on the hot path.
type Provider interface {
	StreamEventTypes(ctx context.Context) (map[string]struct{}, error)
	// MatchingSubscriptions is the subscriptions whose events make jobs:
	// ACTIVE or PAUSED, on no connection or one not DISABLED.
	MatchingSubscriptions(ctx context.Context) ([]Subscription, error)
	// HeldSubscriptions is the ids of the subscriptions whose jobs wait
	// (scheduler.HoldCache): not ACTIVE, on a connection not ACTIVE, or with
	// a live replay.
	HeldSubscriptions(ctx context.Context) (map[string]struct{}, error)
	IsPoolHeld(ctx context.Context, poolID string) (bool, error)
	ResolvePoolCode(ctx context.Context, poolID, clientID string) string
}

// Materializer writes PENDING dispatch jobs into Postgres when a STREAM
// delivery's subscription is held or its dispatch pool is.
type Materializer interface {
	Materialize(ctx context.Context, jobs []dispatchjob.DispatchJob) error
}

// TokenSigner signs the HMAC job token verified by /api/dispatch/stream-process.
// Satisfied by *scheduler.DispatchAuthService.
type TokenSigner interface {
	Sign(jobID string) string
}

// Result reports the per-event outcome of Dispatch.
type Result struct {
	// DurableFallback contains indices into the input events slice that must
	// be persisted through the DURABLE path (e.g. compressed payload > 190 KiB
	// or a matched BLOCK_ON_ERROR subscription).
	DurableFallback []int
	// Failed maps input event indices to errors when publishing or
	// materializing one or more matched deliveries failed. Callers should
	// report INTERNAL_ERROR for those slots so the producer/outbox retries.
	Failed map[int]error
	// DispatchedCount is the number of deliveries accepted by the queue.
	DispatchedCount int
	// MaterializedCount is the number of deliveries persisted as PENDING
	// dispatch jobs due to held subscriptions or held dispatch pools.
	MaterializedCount int
}

// Dispatcher fans out STREAM events in-process and publishes matching
// deliveries directly to the message queue.
type Dispatcher struct {
	provider       Provider
	publisher      scheduler.DispatchPublisher
	materializer   Materializer
	signer         TokenSigner
	streamEndpoint string
}

// New constructs a Dispatcher. streamEndpoint is the full URL of
// POST /api/dispatch/stream-process (e.g. http://platform:8080/api/dispatch/stream-process).
func New(
	provider Provider,
	publisher scheduler.DispatchPublisher,
	materializer Materializer,
	signer TokenSigner,
	streamEndpoint string,
) *Dispatcher {
	return &Dispatcher{
		provider:       provider,
		publisher:      publisher,
		materializer:   materializer,
		signer:         signer,
		streamEndpoint: streamEndpoint,
	}
}

// StreamEndpointFromProcessing derives the /api/dispatch/stream-process URL
// from the configured DISPATCH_SCHEDULER_PROCESSING_ENDPOINT
// (e.g. http://localhost:8080/api/dispatch/process -> http://localhost:8080/api/dispatch/stream-process).
func StreamEndpointFromProcessing(processingEndpoint string) string {
	ep := strings.TrimSpace(processingEndpoint)
	if ep == "" {
		return "http://localhost:8080/api/dispatch/stream-process"
	}
	if base, ok := strings.CutSuffix(ep, "/api/dispatch/process"); ok {
		return base + "/api/dispatch/stream-process"
	}
	if base, ok := strings.CutSuffix(ep, "/process"); ok {
		return base + "/stream-process"
	}
	return strings.TrimRight(ep, "/") + "/stream-process"
}

// IsStreamEvent reports whether eventTypeCode is currently configured with
// storage_mode = 'STREAM'.
func (d *Dispatcher) IsStreamEvent(ctx context.Context, eventTypeCode string) (bool, error) {
	if d == nil || d.provider == nil {
		return false, nil
	}
	codes, err := d.provider.StreamEventTypes(ctx)
	if err != nil {
		return false, err
	}
	_, ok := codes[eventTypeCode]
	return ok, nil
}

// Dispatch processes a batch of STREAM events:
//   - Events with no matching subscriptions succeed immediately with
//     zero DB and zero queue writes.
//   - Events whose compressed base64 payload exceeds MaxCompressedBase64Bytes
//     (or that match a BLOCK_ON_ERROR subscription) are returned in
//     Result.DurableFallback so the caller persists them through the DURABLE path.
//   - Matched deliveries whose subscription is held (PAUSED, on a PAUSED
//     connection, or with a live replay) or whose dispatch pool is held are
//     materialized directly into PENDING msg_dispatch_jobs (zero data loss).
//   - All other matched deliveries are published to the queue with a
//     self-contained StreamPayload targeting /api/dispatch/stream-process.
func (d *Dispatcher) Dispatch(ctx context.Context, events []event.Event) (Result, error) {
	var res Result
	if len(events) == 0 {
		return res, nil
	}

	subs, err := d.provider.MatchingSubscriptions(ctx)
	if err != nil {
		return res, fmt.Errorf("streamdispatch: load matching subscriptions: %w", err)
	}
	heldSubs, err := d.provider.HeldSubscriptions(ctx)
	if err != nil {
		slog.WarnContext(ctx, "streamdispatch: held subscription cache failed; falling back to durable", "err", err)
		return res, fmt.Errorf("streamdispatch: load held subscriptions: %w", err)
	}

	type publishEntry struct {
		eventIdx int
		item     scheduler.PublishItem
	}
	type materializeEntry struct {
		eventIdx int
		job      dispatchjob.DispatchJob
	}

	var (
		toPublish     []publishEntry
		toMaterialize []materializeEntry
		poolHeldMemo  = make(map[string]bool)
	)

	isPoolHeld := func(poolID *string) (bool, error) {
		if poolID == nil || *poolID == "" {
			return false, nil
		}
		if held, seen := poolHeldMemo[*poolID]; seen {
			return held, nil
		}
		held, err := d.provider.IsPoolHeld(ctx, *poolID)
		if err != nil {
			return false, err
		}
		poolHeldMemo[*poolID] = held
		return held, nil
	}

	for idx := range events {
		ev := &events[idx]
		streamEventsIngested.Inc()

		// Match the subscriptions that make jobs (same rules as
		// internal/stream/fan_out.go).
		var matched []*Subscription
		hasBlocking := false
		for i := range subs {
			s := &subs[i]
			if !s.matchesEventType(ev.Type) {
				continue
			}
			if !s.matchesClient(ev.ClientID) {
				continue
			}
			// No audience: STREAM events come only through the public event
			// ingest, which cannot address an event to one application (only
			// the platform's own events, written by platformsink, carry one).
			// So the fan-out's audience match always passes here, and a
			// platform event type reaches no application's subscription.
			if !platformevents.ApplicationMayReceive(s.ApplicationCode, ev.Type, nil) {
				continue
			}
			if s.Mode == common.DispatchBlockOnError {
				hasBlocking = true
			}
			matched = append(matched, s)
		}

		if len(matched) == 0 {
			continue
		}
		if hasBlocking {
			// Defensive safety net: BLOCK_ON_ERROR requires durable DB state.
			streamFallbackDurable.Inc()
			res.DurableFallback = append(res.DurableFallback, idx)
			continue
		}

		raw := []byte(ev.Data)
		if len(raw) == 0 {
			raw = []byte("null")
		}
		encoded, err := EncodePayload(raw)
		if err != nil {
			res.fail(idx, fmt.Errorf("encode stream payload: %w", err))
			continue
		}
		if len(encoded) > MaxCompressedBase64Bytes {
			streamFallbackDurable.Inc()
			res.DurableFallback = append(res.DurableFallback, idx)
			continue
		}

		createdAt := ev.CreatedAt.UTC().Truncate(time.Microsecond)
		if createdAt.IsZero() {
			createdAt = time.Now().UTC().Truncate(time.Microsecond)
		}

		var streamMeta []common.StreamMetadata
		var jobMeta []dispatchjob.Metadata
		if len(ev.Context) > 0 {
			streamMeta = make([]common.StreamMetadata, len(ev.Context))
			jobMeta = make([]dispatchjob.Metadata, len(ev.Context))
			for i, c := range ev.Context {
				streamMeta[i] = common.StreamMetadata{Key: c.Key, Value: c.Value}
				jobMeta[i] = dispatchjob.Metadata{Key: c.Key, Value: c.Value}
			}
		}

		rawStr := string(raw)
		var subjectPtr *string
		if ev.Subject != "" {
			subj := ev.Subject
			subjectPtr = &subj
		}

		for _, s := range matched {
			// 13-char untyped TSID — msg_dispatch_jobs.id is VARCHAR(13).
			jobID := tsid.GenerateUntyped()
			msgGroup := dispatchjob.SubscriptionMessageGroup(s.ID, ev.MessageGroup)
			notBefore := offsetFrom(createdAt, s.DelaySeconds)
			expiresAt := offsetFrom(createdAt, s.MaxAgeSeconds)
			idempKey := fmt.Sprintf("%s:%s", ev.ID, s.ID)

			_, subHeld := heldSubs[s.ID]
			poolHeld, err := isPoolHeld(s.DispatchPoolID)
			if err != nil {
				res.fail(idx, fmt.Errorf("check held pool: %w", err))
				continue
			}

			if subHeld || poolHeld {
				// Held subscription or suspended/archived pool: materialize
				// directly into PENDING msg_dispatch_jobs so nothing is lost.
				source := ev.Source
				eventID := ev.ID
				subID := s.ID
				payloadCopy := rawStr
				job := dispatchjob.DispatchJob{
					ID:                 jobID,
					Source:             &source,
					Kind:               dispatchjob.KindEvent,
					Code:               ev.Type,
					Subject:            subjectPtr,
					EventID:            &eventID,
					CorrelationID:      ev.CorrelationID,
					Metadata:           jobMeta,
					TargetURL:          s.Target,
					Protocol:           dispatchjob.ProtocolHTTPWebhook,
					Payload:            &payloadCopy,
					PayloadContentType: "application/json",
					DataOnly:           s.DataOnly,
					ServiceAccountID:   s.ServiceAccountID,
					ClientID:           ev.ClientID,
					SubscriptionID:     &subID,
					ConnectionID:       s.ConnectionID,
					Mode:               s.Mode,
					DispatchPoolID:     s.DispatchPoolID,
					MessageGroup:       msgGroup,
					Sequence:           s.Sequence,
					TimeoutSeconds:     clampUint32(s.TimeoutSeconds),
					Status:             common.DispatchPending,
					MaxRetries:         clampUint32(s.MaxRetries),
					RetryStrategy:      dispatchjob.RetryExponentialBackoff,
					ScheduledFor:       notBefore,
					ExpiresAt:          expiresAt,
					IdempotencyKey:     &idempKey,
					Queue:              s.Queue,
					CreatedAt:          createdAt,
					UpdatedAt:          createdAt,
				}
				toMaterialize = append(toMaterialize, materializeEntry{eventIdx: idx, job: job})
				continue
			}

			var eventGroup *string
			if ev.MessageGroup != nil && *ev.MessageGroup != "" {
				// Only carry raw EventGroup when the per-subscription group key
				// was hashed (over-long group) so EventMessageGroup cannot
				// recover it without a DB lookup.
				probe := &dispatchjob.DispatchJob{SubscriptionID: &s.ID, MessageGroup: msgGroup}
				if _, ok := dispatchjob.EventMessageGroup(probe); !ok {
					eg := *ev.MessageGroup
					eventGroup = &eg
				}
			}

			sp := &common.StreamPayload{
				EventID:          ev.ID,
				Code:             ev.Type,
				Source:           ev.Source,
				Subject:          subjectPtr,
				CorrelationID:    ev.CorrelationID,
				ClientID:         ev.ClientID,
				SubscriptionID:   s.ID,
				ConnectionID:     s.ConnectionID,
				ServiceAccountID: s.ServiceAccountID,
				DispatchPoolID:   s.DispatchPoolID,
				Queue:            s.Queue,
				TargetURL:        s.Target,
				DataOnly:         s.DataOnly,
				TimeoutSeconds:   s.TimeoutSeconds,
				MaxRetries:       s.MaxRetries,
				Sequence:         s.Sequence,
				Mode:             s.Mode,
				MessageGroup:     msgGroup,
				EventGroup:       eventGroup,
				IdempotencyKey:   &idempKey,
				CreatedAt:        createdAt,
				NotBefore:        notBefore,
				ExpiresAt:        expiresAt,
				Metadata:         streamMeta,
				PayloadZstd:      encoded,
				ContentType:      "application/json",
			}

			clientID := deref(ev.ClientID)
			poolID := deref(s.DispatchPoolID)
			poolCode := d.provider.ResolvePoolCode(ctx, poolID, clientID)

			var authToken *string
			if d.signer != nil {
				tok := d.signer.Sign(jobID)
				authToken = &tok
			}

			msg := common.Message{
				ID:              jobID,
				PoolCode:        poolCode,
				AuthToken:       authToken,
				MediationType:   common.MediationTypeHTTP,
				MediationTarget: d.streamEndpoint,
				MessageGroupID:  msgGroup,
				DispatchMode:    s.Mode,
				StreamPayload:   sp,
			}

			toPublish = append(toPublish, publishEntry{
				eventIdx: idx,
				item: scheduler.PublishItem{
					JobID:          jobID,
					ClientID:       clientID,
					SubscriptionID: s.ID,
					Queue:          deref(s.Queue),
					Message:        msg,
				},
			})
		}
	}

	if len(toMaterialize) > 0 {
		jobs := make([]dispatchjob.DispatchJob, len(toMaterialize))
		for i, e := range toMaterialize {
			jobs[i] = e.job
		}
		if d.materializer == nil {
			err := errors.New("streamdispatch: materializer not configured")
			for _, e := range toMaterialize {
				res.fail(e.eventIdx, err)
			}
		} else if err := d.materializer.Materialize(ctx, jobs); err != nil {
			for _, e := range toMaterialize {
				res.fail(e.eventIdx, fmt.Errorf("materialize held stream job: %w", err))
			}
		} else {
			res.MaterializedCount = len(jobs)
			streamMaterializedHeld.Add(float64(len(jobs)))
		}
	}

	if len(toPublish) > 0 {
		items := make([]scheduler.PublishItem, len(toPublish))
		eventByJobID := make(map[string]int, len(toPublish))
		for i, e := range toPublish {
			items[i] = e.item
			eventByJobID[e.item.JobID] = e.eventIdx
		}
		if d.publisher == nil {
			err := errors.New("streamdispatch: publisher not configured")
			for _, e := range toPublish {
				res.fail(e.eventIdx, err)
			}
		} else {
			unpublished, pubErr := d.publisher.Publish(ctx, items)
			if len(unpublished) > 0 {
				if pubErr == nil {
					pubErr = errors.New("streamdispatch: queue publish failed")
				}
				for _, id := range unpublished {
					if idx, ok := eventByJobID[id]; ok {
						res.fail(idx, pubErr)
					}
				}
			}
			published := len(items) - len(unpublished)
			if published > 0 {
				res.DispatchedCount = published
				streamDispatched.Add(float64(published))
			}
		}
	}

	return res, nil
}

func (r *Result) fail(idx int, err error) {
	if r.Failed == nil {
		r.Failed = make(map[int]error)
	}
	if _, exists := r.Failed[idx]; !exists {
		r.Failed[idx] = err
	}
}

func offsetFrom(t time.Time, seconds int32) *time.Time {
	if seconds <= 0 {
		return nil
	}
	at := t.Add(time.Duration(seconds) * time.Second)
	return &at
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func clampUint32(v int32) uint32 {
	if v <= 0 {
		return 0
	}
	return uint32(v)
}
