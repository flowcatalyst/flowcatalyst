package usage

import "testing"

//go:fix inline
func ptr(n int64) *int64 { return new(n) }

func TestCheck(t *testing.T) {
	now := at("2026-12-04T10:30:00Z")
	q := &Quota{PerHour: ptr(10), PerDay: ptr(100), PerMonth: ptr(1000)}

	d := Check(nil, Usage{}, 5, now)
	if d.Outcome != Allowed || d.Window != "" {
		t.Errorf("no quota: %+v", d)
	}

	d = Check(q, Usage{WindowHour: 2, WindowDay: 95, WindowMonth: 500}, 3, now)
	if d.Outcome != Allowed || d.Window != WindowDay || d.Remaining != 2 || !d.WindowEndsAt.Equal(at("2026-12-05T00:00:00Z")) {
		t.Errorf("tightest window: %+v", d)
	}

	// exactly at the limit is allowed; one over is not
	if d = Check(q, Usage{WindowHour: 7}, 3, now); d.Outcome != Allowed || d.Remaining != 0 || d.Window != WindowHour {
		t.Errorf("at the limit: %+v", d)
	}
	if d = Check(q, Usage{WindowHour: 8}, 3, now); d.Outcome != Exceeded || d.Window != WindowHour || d.Used != 8 || d.Quota != 10 {
		t.Errorf("one over: %+v", d)
	}

	// hour and month exceeded: the month, which ends last, is reported
	d = Check(q, Usage{WindowHour: 10, WindowDay: 10, WindowMonth: 1000}, 1, now)
	if d.Outcome != Exceeded || d.Window != WindowMonth || !d.WindowEndsAt.Equal(at("2027-01-01T00:00:00Z")) {
		t.Errorf("the window that ends last: %+v", d)
	}

	// a quota on one window only
	d = Check(&Quota{PerMonth: ptr(5)}, Usage{WindowHour: 1_000_000}, 5, now)
	if d.Outcome != Allowed || d.Window != WindowMonth || d.Remaining != 0 {
		t.Errorf("month only: %+v", d)
	}
}
