package streamdispatch

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	streamEventsIngested = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_events_ingested_total",
		Help: "Total number of STREAM-mode events received at ingest.",
	})
	streamDispatched = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_dispatched_total",
		Help: "Total number of STREAM subscription deliveries published directly to the queue.",
	})
	streamMaterializedHeld = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_materialized_paused_total",
		// The name is kept for dashboards; the deliveries are those held.
		Help: "Total number of STREAM deliveries materialized into PENDING msg_dispatch_jobs because the subscription or its connection was held (paused or disabled) or the dispatch pool was held.",
	})
	streamFallbackDurable = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_fallback_durable_total",
		Help: "Total number of STREAM events routed back to the DURABLE path (e.g. compressed payload exceeds queue limit).",
	})
	streamDelivered = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_delivered_total",
		Help: "Total number of STREAM deliveries completed 2xx via /api/dispatch/stream-process with zero Postgres/S3 writes.",
	})
	streamMaterializedFailed = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_materialized_failed_total",
		Help: "Total number of STREAM deliveries materialized into msg_dispatch_jobs on first failure (retryable, deferred, or terminal).",
	})
	streamExpired = promauto.NewCounter(prometheus.CounterOpts{
		Name: "fc_stream_expired_total",
		Help: "Total number of STREAM deliveries dropped at /api/dispatch/stream-process because expiresAt had passed.",
	})
)

// ObserveDelivered increments fc_stream_delivered_total.
func ObserveDelivered() { streamDelivered.Inc() }

// ObserveMaterializedFailed increments fc_stream_materialized_failed_total.
func ObserveMaterializedFailed() { streamMaterializedFailed.Inc() }

// ObserveMaterializedHeld increments fc_stream_materialized_paused_total.
func ObserveMaterializedHeld() { streamMaterializedHeld.Inc() }

// ObserveExpired increments fc_stream_expired_total.
func ObserveExpired() { streamExpired.Inc() }
