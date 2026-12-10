package postgres

import (
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// T14 (docs/spec/router-deferral-handback.md, R5): Postgres answers true —
// Nack's visible_at update genuinely holds a row back for its delay, and R4
// additionally blocks a delayed group head's successors from claiming ahead
// of it (see postgres_deferral_handback_test.go, build tag integration, for
// T9-T11). Needs no database: HonoursDelayedReturn touches neither q.pool
// nor q.cfg.
func TestHonoursDelayedReturnIsTrue(t *testing.T) {
	q := &Queue{}
	if !q.HonoursDelayedReturn() {
		t.Fatal("Postgres must answer true — see queue.Consumer.HonoursDelayedReturn's doc comment")
	}
}

func TestRowIDFromReceipt(t *testing.T) {
	cases := []struct {
		receipt string
		want    string
	}{
		{"550e8400-e29b-41d4-a716-446655440000:msg-123", "msg-123"},
		{"550e8400-e29b-41d4-a716-446655440000:ns:msg:456", "ns:msg:456"},
		{"550e8400-e29b-41d4-a716-446655440000:", ""},
		{"not-a-uuid:msg-123", ""},
		{"plain-receipt", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := rowIDFromReceipt(tc.receipt); got != tc.want {
			t.Errorf("rowIDFromReceipt(%q) = %q, want %q", tc.receipt, got, tc.want)
		}
	}
}

func TestUnmarshalQueuedMessageLenientJSON(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		wantID string
	}{
		{
			name:   "PascalCase keys",
			body:   `{"Id":"msg-1","MediationType":"HTTP","MediationTarget":"https://example.com/hook"}`,
			wantID: "msg-1",
		},
		{
			name:   "duplicate keys",
			body:   `{"id":"msg-old","id":"msg-2","mediationType":"HTTP","mediationTarget":"https://example.com/hook"}`,
			wantID: "msg-2",
		},
		{
			name:   "invalid UTF-8 in string field",
			body:   "{\"id\":\"msg-3\",\"poolCode\":\"P\xff\",\"mediationType\":\"HTTP\",\"mediationTarget\":\"https://example.com/hook\"}",
			wantID: "msg-3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var m common.Message
			if err := unmarshalQueuedMessage(tc.body, &m); err != nil {
				t.Fatalf("unmarshalQueuedMessage failed on %s: %v", tc.name, err)
			}
			if m.ID != tc.wantID {
				t.Fatalf("ID = %q, want %q", m.ID, tc.wantID)
			}
			if m.MediationType != common.MediationTypeHTTP {
				t.Fatalf("MediationType = %q, want %q", m.MediationType, common.MediationTypeHTTP)
			}
		})
	}
}
