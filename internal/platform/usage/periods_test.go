package usage

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestWindows(t *testing.T) {
	w := Windows(at("2026-12-31T23:59:59.9+02:00")) // 21:59:59.9 UTC
	want := [3]Window{
		{WindowHour, at("2026-12-31T21:00:00Z"), at("2026-12-31T22:00:00Z")},
		{WindowDay, at("2026-12-31T00:00:00Z"), at("2027-01-01T00:00:00Z")},
		{WindowMonth, at("2026-12-01T00:00:00Z"), at("2027-01-01T00:00:00Z")},
	}
	for i := range want {
		if w[i].Kind != want[i].Kind || !w[i].Start.Equal(want[i].Start) || !w[i].End.Equal(want[i].End) {
			t.Errorf("window %d = %+v, want %+v", i, w[i], want[i])
		}
	}
}

func TestOpenPeriodAndLate(t *testing.T) {
	// three days of grace: November is open until 4 December 00:00 UTC
	if got := OpenPeriodStart(at("2026-12-03T23:59:59Z"), 3); !got.Equal(at("2026-11-01T00:00:00Z")) {
		t.Errorf("open period on 3 December = %v", got)
	}
	if got := OpenPeriodStart(at("2026-12-04T00:00:00Z"), 3); !got.Equal(at("2026-12-01T00:00:00Z")) {
		t.Errorf("open period on 4 December = %v", got)
	}
	if got := CloseAt(at("2026-11-17T08:00:00Z"), 3); !got.Equal(at("2026-12-04T00:00:00Z")) {
		t.Errorf("CloseAt = %v", got)
	}
	now := at("2026-12-04T10:00:00Z")
	for name, c := range map[string]struct {
		occurred string
		late     bool
	}{
		"now":                            {"2026-12-04T10:00:00Z", false},
		"ten minutes ago":                {"2026-12-04T09:50:00Z", false},
		"five minutes ahead":             {"2026-12-04T10:05:00Z", false},
		"six minutes ahead":              {"2026-12-04T10:06:00Z", true},
		"the first instant of the month": {"2026-12-01T00:00:00Z", false},
		"the closed month":               {"2026-11-30T23:59:59Z", true},
	} {
		got, late := CountedAt(at(c.occurred), now, 3, time.Time{})
		if late != c.late {
			t.Errorf("%s: late = %v, want %v", name, late, c.late)
		}
		if want := at(c.occurred); !late && !got.Equal(want) {
			t.Errorf("%s: counted at %v, want %v", name, got, want)
		}
		if late && !got.Equal(now) {
			t.Errorf("%s: a late entry counts at its arrival, got %v", name, got)
		}
	}
	// during the grace, the previous month still counts as itself
	if _, late := CountedAt(at("2026-11-30T23:00:00Z"), at("2026-12-02T00:00:00Z"), 3, time.Time{}); late {
		t.Error("an entry of November arriving on 2 December is not late")
	}
	// ... unless the close job has closed November already
	if _, late := CountedAt(at("2026-11-30T23:00:00Z"), at("2026-12-02T00:00:00Z"), 3, at("2026-11-01T00:00:00Z")); !late {
		t.Error("an entry of a closed period is late")
	}
	if got := ClosablePeriod(at("2026-12-03T23:59:59Z"), 3); !got.Equal(at("2026-10-01T00:00:00Z")) {
		t.Errorf("closable on 3 December = %v", got)
	}
	if got := ClosablePeriod(at("2026-12-04T00:00:00Z"), 3); !got.Equal(at("2026-11-01T00:00:00Z")) {
		t.Errorf("closable on 4 December = %v", got)
	}
}

func TestPeriods(t *testing.T) {
	p, ok := ParsePeriod("2026-11")
	if !ok || !p.Equal(at("2026-11-01T00:00:00Z")) || Period(p) != "2026-11" {
		t.Fatalf("ParsePeriod = %v %v", p, ok)
	}
	for _, bad := range []string{"2026-13", "2026-1", "26-11", "2026-11-01", ""} {
		if _, ok := ParsePeriod(bad); ok {
			t.Errorf("ParsePeriod(%q) accepted", bad)
		}
	}
}

func TestConfigDefaults(t *testing.T) {
	c := Config{GraceDays: -1}.WithDefaults()
	if c.RetentionDays != DefaultRetentionDays || c.GraceDays != DefaultGraceDays || c.CloseInterval != DefaultCloseInterval {
		t.Fatalf("defaults = %+v", c)
	}
	c = Config{RetentionDays: 10, GraceDays: 0}.WithDefaults()
	if c.RetentionDays != MinRetentionDays || c.GraceDays != 0 {
		t.Fatalf("clamped = %+v", c)
	}
}
