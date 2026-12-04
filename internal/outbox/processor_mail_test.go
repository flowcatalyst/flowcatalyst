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

// mailItem is a MAIL row as the framework writes it (its conformance/mail/messages.json shape).
func mailItem(id string) Item {
	return Item{ID: id, ItemType: common.OutboxItemMail, Payload: json.RawMessage(
		`{"id":"` + id + `","type":"shop:billing:invoice:issued","to":[{"address":"zoe@example.com"}],` +
			`"subject":"Your invoice","text":"Hello","correlationId":"c-1","clientCode":"acme"}`)}
}

func TestMailItemTypeRoutesToTheMailBatch(t *testing.T) {
	if got := common.OutboxItemMail.APIPath(); got != "/api/mail/batch" {
		t.Fatalf("APIPath = %q", got)
	}
	if ty, ok := common.ParseOutboxItemType("MAIL"); !ok || ty != common.OutboxItemMail {
		t.Fatal("MAIL does not parse")
	}
	if !slices.Contains(common.AllOutboxItemTypes, common.OutboxItemMail) {
		t.Fatal("MAIL is not in AllOutboxItemTypes")
	}
}

// MAIL rows go to /api/mail/batch with their payloads unchanged; ACCEPTED and DUPLICATE (both
// SUCCESS) clear the row, a refusal is kept terminal with its code in the stored message.
func TestProcessorDeliversMailRowsAndKeepsARefusal(t *testing.T) {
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
			`{"id":"m1","status":"SUCCESS","code":"ACCEPTED"},` +
			`{"id":"m0","status":"SUCCESS","code":"DUPLICATE"},` +
			`{"id":"m3","status":"BAD_REQUEST","code":"TYPE_NOT_FOUND","error":"TYPE_NOT_FOUND: no mail type shop:billing:invoice:issued"}]}`))
	}))
	defer srv.Close()
	repo := &recordRepo{}
	cfg := DefaultConfig()
	cfg.PlatformURL = srv.URL
	p := NewProcessor(cfg, repo)

	p.dispatchBatch(context.Background(), []Item{mailItem("m1"), mailItem("m2"), mailItem("m3")})

	mu.Lock()
	defer mu.Unlock()
	if path != "/api/mail/batch" {
		t.Fatalf("posted to %q", path)
	}
	if !strings.Contains(string(body), string(mailItem("m3").Payload)) {
		t.Fatalf("the payload was not sent unchanged: %s", body)
	}
	repo.mu.Lock()
	defer repo.mu.Unlock()
	if !slices.Equal(repo.succeeded, []string{"m1", "m2"}) {
		t.Fatalf("succeeded = %v, want m1 m2 (a duplicate answers the first message's id, positionally)", repo.succeeded)
	}
	if !slices.Equal(repo.failed, []string{"m3"}) || repo.requeues[0] || !strings.Contains(repo.messages[0], "TYPE_NOT_FOUND") {
		t.Fatalf("failed = %v requeue = %v messages = %v, want m3 terminal with its code", repo.failed, repo.requeues, repo.messages)
	}
}
