package meter

import (
	"strings"
	"testing"
)

func TestParseCode(t *testing.T) {
	seg, err := ParseCode("orders:fulfilment:shipment:dispatched")
	if err != nil || seg != (Segments{"orders", "fulfilment", "shipment", "dispatched"}) {
		t.Fatalf("ParseCode = %+v, %v", seg, err)
	}
	for _, bad := range []string{
		"", "orders:fulfilment:shipment", "orders:fulfilment:shipment:dispatched:x", "Orders:a:b:c",
		"orders:a:b:", "orders:1a:b:c", "orders:a b:c:d", "a:b:c:" + strings.Repeat("d", 300),
	} {
		if _, err := ParseCode(bad); err == nil {
			t.Errorf("ParseCode(%q) accepted", bad)
		}
	}
}

func TestValidUnit(t *testing.T) {
	for _, ok := range []string{"count", "bytes", "byte-hours", "s", "a" + strings.Repeat("b", 31)} {
		if !ValidUnit(ok) {
			t.Errorf("ValidUnit(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "Count", "1byte", "a" + strings.Repeat("b", 32), "kilo bytes"} {
		if ValidUnit(bad) {
			t.Errorf("ValidUnit(%q) = true", bad)
		}
	}
}
