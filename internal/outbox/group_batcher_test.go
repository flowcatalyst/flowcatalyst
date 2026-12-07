package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// 50 distinct message groups claimed in one tick are sent in a single HTTP
// batch request (not 50 individual requests) and marked succeeded in bulk.
func TestGroupedWave_DistinctGroupsBatchIntoOneRequest(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	items := make([]Item, 50)
	for i := range items {
		items[i] = pushItem(fmt.Sprintf("g-%02d", i+1), fmt.Sprintf("ord:%02d", i+1))
		items[i].CreatedAt = at.Add(time.Duration(i) * time.Millisecond)
	}
	log := &requestLog{}
	srv := httptest.NewServer(log)
	defer srv.Close()

	repo := newMemRepo(items...)
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	cfg.BatchSize = 100
	cfg.PollInterval = 5 * time.Millisecond
	p := NewProcessor(cfg, repo)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	waitFor(t, 5*time.Second, "all 50 distinct groups delivered", func() bool { return repo.remaining() == 0 && p.InFlight() == 0 })
	cancel()
	<-done

	sent := log.sent()
	if len(sent) != 1 || len(sent[0]) != 50 {
		t.Fatalf("got %d requests (%v), want 1 batch request of 50 distinct groups", len(sent), sent)
	}
	if s, f := p.Totals(); s != 50 || f != 0 {
		t.Fatalf("totals = %d/%d, want 50/0", s, f)
	}
}

// Multiple groups each with 3 rows dispatch in 3 head-of-line waves (3 HTTP
// requests instead of 9), preserving strict FIFO within every group.
func TestGroupedWave_MultiItemGroupsAdvanceInFIFO(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	var items []Item
	groups := []string{"g:a", "g:b", "g:c"}
	for gi, g := range groups {
		for seq := range 3 {
			it := pushItem(fmt.Sprintf("%s-%d", g, seq+1), g)
			it.CreatedAt = at.Add(time.Duration(gi*10+seq) * time.Millisecond)
			items = append(items, it)
		}
	}
	log := &requestLog{}
	srv := httptest.NewServer(log)
	defer srv.Close()

	repo := newMemRepo(items...)
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	cfg.BatchSize = 100
	cfg.PollInterval = 5 * time.Millisecond
	p := NewProcessor(cfg, repo)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	waitFor(t, 5*time.Second, "all 9 grouped rows delivered", func() bool { return repo.remaining() == 0 && p.InFlight() == 0 })
	cancel()
	<-done

	sent := log.sent()
	if len(sent) != 3 {
		t.Fatalf("got %d requests %v, want 3 waves", len(sent), sent)
	}
	for waveIdx, req := range sent {
		if len(req) != 3 {
			t.Fatalf("wave %d had %v, want 3 items (1 per group)", waveIdx, req)
		}
		want := []string{
			fmt.Sprintf("g:a-%d", waveIdx+1),
			fmt.Sprintf("g:b-%d", waveIdx+1),
			fmt.Sprintf("g:c-%d", waveIdx+1),
		}
		got := slices.Clone(req)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("wave %d = %v, want %v", waveIdx, got, want)
		}
	}
}

// A whole-request 400 (like dispatch-jobs/batch rejecting one bad item in a
// batch) is bisected so ONLY the offending group is refused and blocked; peer
// groups in the same wave succeed and advance to their subsequent rows.
func TestGroupedWave_WholeRequest400BisectsToIsolatePoisonGroup(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	items := []Item{
		pushItem("a-1", "grp:a"), pushItem("a-2", "grp:a"),
		pushItem("b-1", "grp:b"), pushItem("b-2", "grp:b"), // b-1 triggers whole-request 400
		pushItem("c-1", "grp:c"), pushItem("c-2", "grp:c"),
		pushItem("d-1", "grp:d"), pushItem("d-2", "grp:d"),
	}
	for i := range items {
		items[i].CreatedAt = at.Add(time.Duration(i) * time.Millisecond)
	}

	log := &requestLog{answer: func(w http.ResponseWriter, ids []string) bool {
		if slices.Contains(ids, "b-1") {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		return false
	}}
	srv := httptest.NewServer(log)
	defer srv.Close()

	repo := newMemRepo(items...)
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	cfg.BatchSize = 100
	cfg.PollInterval = 5 * time.Millisecond
	cfg.BlockOnError = true
	p := NewProcessor(cfg, repo)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	// Remaining: b-1 (BAD_REQUEST) and b-2 (PENDING behind blocked grp:b).
	waitFor(t, 5*time.Second, "all innocent groups delivered", func() bool { return repo.remaining() == 2 && p.InFlight() == 0 })
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done

	if r, ok := repo.row("b-1"); !ok || r.status != common.OutboxBadRequest || r.retries != 1 {
		t.Fatalf("b-1 = %+v, want BAD_REQUEST with 1 retry", r)
	}
	if r, ok := repo.row("b-2"); !ok || r.status != common.OutboxPending || r.retries != 0 {
		t.Fatalf("b-2 = %+v, want untouched PENDING", r)
	}
	blocked := p.BlockedGroups()
	if len(blocked) != 1 || blocked[0].Group != "grp:b" || blocked[0].BlockedItemID != "b-1" {
		t.Fatalf("blocked = %+v, want only grp:b on b-1", blocked)
	}
	if s, f := p.Totals(); s != 6 || f != 1 {
		t.Fatalf("totals = %d/%d, want 6/1", s, f)
	}
}

// Per-item retryable error (e.g. PAYLOAD_STORE_UNAVAILABLE) for one group in a
// wave backs off and releases only that group's trailing rows while peer groups
// in the same wave succeed and advance immediately.
func TestGroupedWave_PerItemRetryableHoldsOnlyFailingGroup(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	items := []Item{
		pushItem("a-1", "grp:a"), pushItem("a-2", "grp:a"),
		pushItem("b-1", "grp:b"), pushItem("b-2", "grp:b"),
	}
	for i := range items {
		items[i].CreatedAt = at.Add(time.Duration(i) * time.Millisecond)
	}

	var mu sync.Mutex
	b1FailedOnce := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := pushIDs(r)
		mu.Lock()
		res := make([]map[string]string, len(got))
		for i, id := range got {
			if id == "b-1" && !b1FailedOnce {
				b1FailedOnce = true
				res[i] = map[string]string{"status": "INTERNAL_ERROR", "error": "PAYLOAD_STORE_UNAVAILABLE"}
			} else {
				res[i] = map[string]string{"status": "SUCCESS"}
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	}))
	defer srv.Close()

	repo := newMemRepo(items...)
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	cfg.BatchSize = 100
	cfg.PollInterval = 5 * time.Millisecond
	cfg.RetryBackoffBase = 20 * time.Millisecond
	cfg.RetryBackoffMax = 40 * time.Millisecond
	p := NewProcessor(cfg, repo)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	waitFor(t, 5*time.Second, "all rows eventually delivered", func() bool { return repo.remaining() == 0 && p.InFlight() == 0 })
	cancel()
	<-done

	if s, f := p.Totals(); s != 4 || f != 0 {
		t.Fatalf("totals = %d/%d, want 4/0", s, f)
	}
	if r := p.Retried(); r != 1 {
		t.Fatalf("retried = %d, want 1", r)
	}
}

// With BlockOnError=false, a refused item in a grouped wave stays failed and
// its group advances to its subsequent items in the next wave.
func TestGroupedWave_BlockOnErrorFalseAdvancesPastRefused(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	items := []Item{
		pushItem("a-1", "grp:a"), pushItem("a-2", "grp:a"),
		pushItem("b-1", "grp:b"), pushItem("b-2", "grp:b"),
	}
	for i := range items {
		items[i].CreatedAt = at.Add(time.Duration(i) * time.Millisecond)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := pushIDs(r)
		res := make([]map[string]string, len(got))
		for i, id := range got {
			if id == "a-1" {
				res[i] = map[string]string{"status": "BAD_REQUEST", "error": "invalid"}
			} else {
				res[i] = map[string]string{"status": "SUCCESS"}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	}))
	defer srv.Close()

	repo := newMemRepo(items...)
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	cfg.BatchSize = 100
	cfg.PollInterval = 5 * time.Millisecond
	cfg.BlockOnError = false
	p := NewProcessor(cfg, repo)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	waitFor(t, 5*time.Second, "a-2 and grp:b delivered", func() bool { return repo.remaining() == 1 && p.InFlight() == 0 })
	cancel()
	<-done

	if r, ok := repo.row("a-1"); !ok || r.status != common.OutboxBadRequest {
		t.Fatalf("a-1 = %+v, want BAD_REQUEST", r)
	}
	if s, f := p.Totals(); s != 3 || f != 1 {
		t.Fatalf("totals = %d/%d, want 3/1", s, f)
	}
	if len(p.BlockedGroups()) != 0 {
		t.Fatalf("BlockOnError=false must not block groups: %+v", p.BlockedGroups())
	}
}
