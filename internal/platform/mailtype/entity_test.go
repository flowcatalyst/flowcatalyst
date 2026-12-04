package mailtype_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
)

func TestParseCode(t *testing.T) {
	seg, err := mailtype.ParseCode("orders:billing:invoice:issued")
	require.NoError(t, err)
	assert.Equal(t, mailtype.Segments{Application: "orders", Subdomain: "billing", Aggregate: "invoice", Message: "issued"}, seg)
	for _, bad := range []string{"", "orders:billing:invoice", "orders:billing:invoice:issued:x", "Orders:b:c:d", "o:b:c:1d", "o:b::d", "o:b:c:" + strings.Repeat("x", 101)} {
		_, err := mailtype.ParseCode(bad)
		assert.Error(t, err, bad)
	}
}

// The operator's window wins over the declared one, in either direction, including off.
func TestRepeatWindow(t *testing.T) {
	ty := mailtype.Type{DeclaredRepeatWindowSeconds: 600}
	assert.Equal(t, 10*time.Minute, ty.RepeatWindow())
	off := int32(0)
	ty.RepeatWindowSeconds = &off
	assert.Equal(t, time.Duration(0), ty.RepeatWindow())
	day := int32(86_400)
	ty.RepeatWindowSeconds = &day
	assert.Equal(t, 24*time.Hour, ty.RepeatWindow())
}

// A type's meter code is a valid meter code, under the platform application, and names the type.
func TestMeterCode(t *testing.T) {
	ty := mailtype.New("app_X", mailtype.Segments{Application: "orders", Subdomain: "billing", Aggregate: "invoice", Message: "issued"},
		"orders:billing:invoice:issued", "Invoice issued", nil, 600, "app_PLATFORM", time.Now().UTC())
	code := mailtype.MeterCode("orders", ty.ID)
	m := ty.NewMeter()
	require.NotNil(t, m)
	assert.Equal(t, code, m.Code)
	assert.Equal(t, m.ID, ty.MeterID)
	assert.Equal(t, "app_PLATFORM", m.ApplicationID)
	assert.Equal(t, "Mail: Invoice issued", m.Name)
	assert.Equal(t, mailtype.MeterUnit, m.Unit)
	seg, err := meter.ParseCode(code)
	require.NoError(t, err, code)
	assert.Equal(t, "platform", seg.Application)
	assert.Equal(t, "mail", seg.Subdomain)
	assert.Equal(t, "orders", seg.Aggregate)
	assert.True(t, strings.HasPrefix(seg.Meter, "mlt-"), seg.Meter)
	assert.True(t, meter.ValidUnit(mailtype.MeterUnit))
	assert.Len(t, []rune(mailtype.MeterName(strings.Repeat("é", 120))), mailtype.MaxNameLength)
}
