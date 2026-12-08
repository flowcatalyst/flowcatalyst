package postgres

import "testing"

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
