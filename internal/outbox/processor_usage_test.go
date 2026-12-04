package outbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

func usageItem(id string) Item {
	return Item{ID: id, ItemType: common.OutboxItemUsage, Payload: json.RawMessage(
		`{"id":"` + id + `","meter":"shop:sales:order:placed","quantity":1,"occurredAt":"2026-12-04T10:00:00Z","clientCode":"acme","correlationId":"c-1"}`)}
}

func TestUsageItemTypeRoutesToTheUsageBatch(t *testing.T) {
	if got := common.OutboxItemUsage.APIPath(); got != "/api/usage/batch" {
		t.Fatalf("APIPath = %q", got)
	}
	if ty, ok := common.ParseOutboxItemType("USAGE"); !ok || ty != common.OutboxItemUsage {
		t.Fatal("USAGE does not parse")
	}
	if !slices.Contains(common.AllOutboxItemTypes, common.OutboxItemUsage) {
		t.Fatal("USAGE is not in AllOutboxItemTypes")
	}
}

// USAGE rows go to /api/usage/batch with their payloads unchanged; ACCEPTED and DUPLICATE (both
// SUCCESS) clear the row, a refusal is kept terminal with its code in the stored message.
func TestProcessorDeliversUsageRowsAndKeepsARefusal(t *testing.T) {
	var mu sync.Mutex
	var path string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		path = r.URL.Path
		body, _ = io.ReadAll(r.Body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[` +
			`{"id":"u1","status":"SUCCESS","code":"ACCEPTED"},` +
			`{"id":"u2","status":"SUCCESS","code":"DUPLICATE"},` +
			`{"id":"u3","status":"BAD_REQUEST","code":"METER_NOT_FOUND","error":"METER_NOT_FOUND: no meter shop:sales:order:placed"}]}`))
	}))
	defer srv.Close()
	repo := &recordRepo{}
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	p := NewProcessor(cfg, repo)

	p.dispatchBatch(context.Background(), []Item{usageItem("u1"), usageItem("u2"), usageItem("u3")})

	mu.Lock()
	defer mu.Unlock()
	if path != "/api/usage/batch" {
		t.Fatalf("posted to %q", path)
	}
	if !strings.Contains(string(body), string(usageItem("u3").Payload)) {
		t.Fatalf("the payload was not sent unchanged: %s", body)
	}
	repo.mu.Lock()
	defer repo.mu.Unlock()
	if !slices.Equal(repo.succeeded, []string{"u1", "u2"}) {
		t.Fatalf("succeeded = %v, want u1 u2", repo.succeeded)
	}
	if !slices.Equal(repo.failed, []string{"u3"}) || repo.requeues[0] || !strings.Contains(repo.messages[0], "METER_NOT_FOUND") {
		t.Fatalf("failed = %v requeue = %v messages = %v, want u3 terminal with its code", repo.failed, repo.requeues, repo.messages)
	}
}
