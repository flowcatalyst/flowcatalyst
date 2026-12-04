package mail

import "github.com/prometheus/client_golang/prometheus"

// MetricsRegistry holds mail's series (docs/mail-spec.md section 13); the server mounts it on the
// metrics listener. Labels never carry an address, a subject, a reference or a client.
var MetricsRegistry = prometheus.NewRegistry()

var (
	// IngestItems counts ingested items by application and result code.
	IngestItems = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fc_mail_ingest_items_total", Help: "Mail items ingested, by application and result code.",
	}, []string{"application", "result"})
	// IngestRejected counts whole-batch 429s by application and code.
	IngestRejected = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fc_mail_ingest_rejected_total", Help: "Mail batches refused with 429, by application and code.",
	}, []string{"application", "code"})
	deliveriesTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fc_mail_deliveries_total", Help: "Mail delivery outcomes, by application and outcome.",
	}, []string{"application", "outcome"})
	providerSends = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fc_mail_provider_sends_total", Help: "Provider send attempts, by provider and result.",
	}, []string{"provider", "result"})
	providerSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "fc_mail_provider_send_seconds", Help: "Provider send latency.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
	}, []string{"provider"})
	// Callbacks counts provider callbacks by provider and result (applied, ignored, unknown,
	// invalid_signature).
	Callbacks = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fc_mail_callbacks_total", Help: "Provider callbacks, by provider and result.",
	}, []string{"provider", "result"})
	surgePauses = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fc_mail_surge_pauses_total", Help: "Mail types paused for a surge, by application.",
	}, []string{"application"})
	dueGauge = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "fc_mail_due", Help: "Mail deliveries due and not yet decided, at the last pass.",
	})
)

func init() {
	MetricsRegistry.MustRegister(IngestItems, IngestRejected, deliveriesTotal, providerSends, providerSeconds,
		Callbacks, surgePauses, dueGauge)
}
