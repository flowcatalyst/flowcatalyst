// Package queue provides a multi-backend message queue abstraction:
// a Consumer interface, a Publisher interface, and per-backend
// implementations registered at runtime.
//
// Phase 1 ships:
//   - Postgres backend (used by the embedded-queue dev path and as the
//     prod fallback when SQS is unavailable)
//   - SQLite backend (fcdev embedded mode)
//   - SQS backend (production)
//
// Future backends (NATS, AMQP) plug in via the same Register pattern.
package queue

import (
	"context"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"sync"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// ErrNotImplemented is returned when a backend doesn't support an optional method.
var ErrNotImplemented = errors.New("queue: not implemented for this backend")

// ErrStopped is returned by a Consumer's Poll once the consumer has been
// stopped (Stop called). It is terminal for that consumer object — a stopped
// consumer never resumes — so a poll loop that receives it should exit and let
// the router's stall watchdog respawn a fresh consumer rather than spin on the
// dead one. Backends may return it wrapped; callers match with errors.Is.
var ErrStopped = errors.New("queue: consumer stopped")

// ErrQueueMissing means the broker has no such queue (yet). It is not a
// failure: the platform creates a dispatch queue lazily, on the first message
// published to it, so a queue the router is configured to consume can
// legitimately not exist. A consumer factory returns it instead of a consumer;
// a Poll returns it when the queue disappears under a running consumer. The
// router starts no consumer for the queue, raises no warning, and builds one
// as soon as the queue appears (Manager.RecheckMissingQueues).
var ErrQueueMissing = errors.New("queue: does not exist")

// Metrics captures queue health snapshot.
type Metrics struct {
	QueueIdentifier  string
	PendingMessages  uint64
	InFlightMessages uint64
	TotalPolled      uint64
	TotalAcked       uint64
	TotalNacked      uint64
	TotalDeferred    uint64
}

// Consumer is the trait every queue backend implements for the consume side.
//
// There is deliberately no visibility-extension method. The router does not
// hold a message's visibility open while it works: it lets the window lapse
// and recognises the redelivery instead (the in-flight tracker adopts the
// fresher receipt handle), which is the same path a crashed router relies on.
// One mechanism, exercised constantly, beats two where the rare one rots — an
// ExtendVisibility existed on all three backends for some time with no caller.
type Consumer interface {
	// Identifier returns a stable name for this consumer (typically the queue URL).
	Identifier() string
	// Poll fetches up to maxMessages messages.
	//
	// Every returned QueuedMessage.BrokerMessageID MUST be STABLE across
	// redeliveries of the same message: the router's duplicate filter takes a
	// changed broker id under a known app message id to mean a *different* copy
	// — an external process requeued work the pipeline still owns — and ACKs
	// (deletes) the arrival. A per-delivery id therefore makes the broker
	// destroy its own copy on every redelivery, leaving the in-memory copy as
	// the only one and turning at-least-once into at-most-once. Use the
	// broker's per-message identity (SQS MessageId, the queue row id, the
	// JetStream *stream* sequence), never a per-delivery counter.
	Poll(ctx context.Context, maxMessages uint32) ([]common.QueuedMessage, error)
	// Ack deletes the message from the queue. brokerMessageID is the broker's
	// own id for the message (common.QueuedMessage.BrokerMessageID), passed
	// explicitly because a receipt handle alone can't identify the message
	// across a redelivery: SQS needs the broker id to remember that it deleted
	// this message, and deriving it from the receipt requires state that may
	// have been evicted by then. Empty when the caller genuinely has no id.
	Ack(ctx context.Context, receipt string, brokerMessageID string) error
	// Nack marks the message visible again after delay. Counts as a failure.
	Nack(ctx context.Context, receipt string, delaySeconds *uint32) error
	// Defer marks the message visible again without counting as a failure.
	// Use for backpressure / rate-limiting; default falls back to Nack.
	Defer(ctx context.Context, receipt string, delaySeconds *uint32) error
	// HonoursDelayedReturn reports whether a Nack's delay is actually
	// enforced by this backend before it redelivers — R5 (owner ruling
	// 2026-09-17, docs/spec/router-deferral-handback.md, second unit).
	//
	// SQS and Postgres answer true: a Nack genuinely holds the message
	// invisible for the requested delay (Postgres additionally blocks a
	// nacked-with-delay group head's successors from claiming ahead of it —
	// see its Poll doc comment). NATS answers false: its stream is one
	// durable WorkQueue consumer with no per-group subject, so a Nack never
	// blocks a group's successors the way Postgres's claim does, and each
	// redelivery spends one of the stream's limited MaxDeliver attempts —
	// treating a deferral as a hand-back there would turn a bounded number
	// of in-memory retries into the same number of deliveries and then
	// silent, permanent redelivery loss.
	//
	// Deliberately no default: every backend answers explicitly (Go has no
	// default interface methods to omit it from), which is what the router
	// relies on to decide, per delay-bearing deferral, whether to hand the
	// message back to the broker (R1) or keep retrying it in memory (R5).
	HonoursDelayedReturn() bool
	// Healthy reports liveness.
	Healthy() bool
	// Stop signals the consumer to wind down.
	Stop()
	// Metrics returns the broker-side metrics. May call the broker; nil if unavailable.
	Metrics(ctx context.Context) (*Metrics, error)
	// Counters returns process-local counters (atomic reads). Nil if unsupported.
	Counters() *Metrics
}

// ConcurrentPoller is an optional capability interface implemented by queue
// backends whose Poll is safe and beneficial to invoke from multiple concurrent
// poll loops (for example SQS, where ReceiveMessage returns at most 10 messages
// per round trip and QueueConfig.Connections scales poll concurrency).
type ConcurrentPoller interface {
	SupportsConcurrentPolls() bool
}

// Publisher is the produce side.
type Publisher interface {
	Identifier() string
	Publish(ctx context.Context, m common.Message) (string, error)
	PublishBatch(ctx context.Context, msgs []common.Message) ([]string, error)
}

// Embedded combines Consumer + Publisher for in-process queue backends.
type Embedded interface {
	Consumer
	Publisher
	// InitSchema creates the broker's required tables / topics.
	InitSchema(ctx context.Context) error
}

// ConsumerFactory builds a Consumer from a backend-specific URI.
type ConsumerFactory func(ctx context.Context, cfg common.QueueConfig) (Consumer, error)

// PublisherFactory builds a Publisher from a backend-specific URI.
type PublisherFactory func(ctx context.Context, cfg common.QueueConfig) (Publisher, error)

var (
	registryMu  sync.RWMutex
	consumerFs  = make(map[string]ConsumerFactory)
	publisherFs = make(map[string]PublisherFactory)
)

// RegisterConsumer registers a backend-specific consumer factory. Backends
// call this in init() so that NewConsumer can route by scheme.
func RegisterConsumer(scheme string, f ConsumerFactory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	consumerFs[scheme] = f
}

// RegisterPublisher registers a backend-specific publisher factory.
func RegisterPublisher(scheme string, f PublisherFactory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	publisherFs[scheme] = f
}

// NewConsumer builds a Consumer for the supplied URI. The URI scheme
// (e.g. "sqs", "postgres", "sqlite") determines the backend.
func NewConsumer(ctx context.Context, cfg common.QueueConfig) (Consumer, error) {
	scheme := backendScheme(cfg.URI)
	registryMu.RLock()
	f, ok := consumerFs[scheme]
	registryMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("queue: no consumer registered for scheme %q", scheme)
	}
	return f(ctx, cfg)
}

// NewPublisher builds a Publisher for the supplied URI.
func NewPublisher(ctx context.Context, cfg common.QueueConfig) (Publisher, error) {
	scheme := backendScheme(cfg.URI)
	registryMu.RLock()
	f, ok := publisherFs[scheme]
	registryMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("queue: no publisher registered for scheme %q", scheme)
	}
	return f(ctx, cfg)
}

func schemeOf(uri string) string {
	for i := range len(uri) - 2 {
		if uri[i] == ':' && uri[i+1] == '/' && uri[i+2] == '/' {
			return uri[:i]
		}
	}
	return uri
}

// backendScheme maps a queue URI to the registered backend key. It's normally
// just the URI scheme, but AWS SQS queue URLs are full https endpoints
// (https://sqs.<region>.amazonaws.com/<account>/<queue>) — the platform's
// config-sync hands these out verbatim — so an http(s) URL pointing at an SQS
// endpoint is routed to the "sqs" backend rather than a nonexistent "https" one.
func backendScheme(uri string) string {
	scheme := schemeOf(uri)
	if (scheme == "https" || scheme == "http") && isSQSEndpoint(uri) {
		return "sqs"
	}
	return scheme
}

// isSQSEndpoint reports whether uri's host is an AWS SQS service endpoint
// (sqs.<region>.amazonaws.com or sqs-fips.<region>.amazonaws.com[.cn]).
func isSQSEndpoint(uri string) bool {
	u, err := neturl.Parse(uri)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return (strings.HasPrefix(host, "sqs.") || strings.HasPrefix(host, "sqs-fips.")) &&
		strings.Contains(host, ".amazonaws.")
}

type urgentAckKey struct{}

// WithUrgentAck marks an Ack call as urgent: the caller (the router, for an
// ORDERED message whose group cannot proceed until the ack lands) must not be
// held back by a backend's ack batching. Backends that do not batch acks
// ignore it.
func WithUrgentAck(ctx context.Context) context.Context {
	return context.WithValue(ctx, urgentAckKey{}, true)
}

// IsUrgentAck reports whether ctx was marked by WithUrgentAck.
func IsUrgentAck(ctx context.Context) bool {
	v, _ := ctx.Value(urgentAckKey{}).(bool)
	return v
}
