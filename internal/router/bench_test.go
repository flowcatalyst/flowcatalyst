package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/queue"
)

func BenchmarkCircuitBreakerParallel(b *testing.B) {
	cb := NewCircuitBreaker(DefaultBreakerConfig())
	for range 200 {
		_ = cb.Allow()
		cb.RecordSuccess()
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := cb.Allow(); err == nil {
				cb.RecordSuccess()
			}
		}
	})
}

func BenchmarkPoolMetricsParallel(b *testing.B) {
	c := NewPoolMetricsCollector()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.RecordSuccess(12)
		}
	})
}

func BenchmarkHealthRecordParallel(b *testing.B) {
	h := NewHealthService(HealthServiceConfig{}, nil)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			h.RecordPoolResult("POOL-A", true)
		}
	})
}

func BenchmarkRateLimiterUnlimitedParallel(b *testing.B) {
	rl := NewRateLimiter(0)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = rl.Wait(ctx)
		}
	})
}

func BenchmarkGroupFlushNotSuppressedParallel(b *testing.B) {
	fl := NewGroupFlushRegistry()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = fl.Suppressed("order-group-42")
		}
	})
}

func BenchmarkWarningServiceOverflow(b *testing.B) {
	ws := NewWarningService(WarningServiceConfig{MaxWarnings: 1000})
	for range 1000 {
		ws.Add(WarningCategoryConfiguration, WarningWarning, "seed", "bench")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ws.Add(WarningCategoryConfiguration, WarningWarning, "overflow", "bench")
	}
}

type noopBenchMediator struct{}

func (noopBenchMediator) Mediate(context.Context, *common.Message) common.MediationOutcome {
	return common.Success(http.StatusOK)
}

type noopBenchConsumer struct{}

func (noopBenchConsumer) Identifier() string                                     { return "q-bench" }
func (noopBenchConsumer) Poll(context.Context, uint32) ([]common.QueuedMessage, error) { return nil, nil }
func (noopBenchConsumer) Ack(context.Context, string, string) error              { return nil }
func (noopBenchConsumer) Nack(context.Context, string, *uint32) error            { return nil }
func (noopBenchConsumer) Defer(context.Context, string, *uint32) error           { return nil }
func (noopBenchConsumer) HonoursDelayedReturn() bool                             { return true }
func (noopBenchConsumer) Healthy() bool                                          { return true }
func (noopBenchConsumer) Stop()                                                  {}
func (noopBenchConsumer) Metrics(context.Context) (*queue.Metrics, error)        { return nil, nil }
func (noopBenchConsumer) Counters() *queue.Metrics                               { return nil }

func BenchmarkPoolProcessOneParallel(b *testing.B) {
	prevLabels := profilerLabels.Swap(false)
	defer profilerLabels.Store(prevLabels)

	tr := NewInFlightTracker()
	health := NewHealthService(HealthServiceConfig{}, nil)
	var cons queue.Consumer = noopBenchConsumer{}
	p := NewPool(common.PoolConfig{Code: "BENCH", Concurrency: 64}, noopBenchMediator{}, tr, func(string) queue.Consumer {
		return cons
	})
	p.results = health.RecordPoolResult

	ctx := context.Background()
	var seq atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			id := strconv.FormatUint(seq.Add(1), 36)
			qm := common.QueuedMessage{
				Message: common.Message{
					ID:              id,
					PoolCode:        "BENCH",
					DispatchMode:    common.DispatchImmediate,
					MediationType:   common.MediationTypeHTTP,
					MediationTarget: "http://example.com/webhook",
				},
				ReceiptHandle:   "rh-" + id,
				BrokerMessageID: id,
				QueueIdentifier: "q-bench",
			}
			tr.Register(common.NewInFlightMessage(&qm.Message, qm.BrokerMessageID, qm.QueueIdentifier, "1", qm.ReceiptHandle))
			_ = p.processOne(ctx, qm)
		}
	})
}

func BenchmarkHTTPMediatorMediate(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ack":true}`))
	}))
	defer srv.Close()

	cfg := DevMediatorConfig()
	breakers := NewBreakerRegistry(DefaultBreakerConfig())
	med := NewHTTPMediator(cfg, breakers)
	defer med.Close()

	secret := "super-secret-signing-key-for-benchmark"
	token := "bench-auth-token"
	ctx := context.Background()
	msg := common.Message{
		ID:              "0H1234567890ABCDEF",
		MediationType:   common.MediationTypeHTTP,
		MediationTarget: srv.URL + "/api/dispatch/process",
		SigningSecret:   &secret,
		AuthToken:       &token,
	}

	// Warm up connection pool and caches.
	if out := med.Mediate(ctx, &msg); out.Result != common.MediationSuccess {
		b.Fatalf("warmup failed: %+v", out)
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if out := med.Mediate(ctx, &msg); out.Result != common.MediationSuccess {
				b.Fatalf("mediate failed: %+v", out)
			}
		}
	})
}
