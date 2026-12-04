package platformevents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestCheckBinding(t *testing.T) {
	refused := []string{
		"platform:admin:client:*",
		"platform:admin:client:suspended",
		"platform:*:*:*",
		"platform:iam:field-worker:*",
		"platform:lifecycle:client:*",
		"platform:mail:*:*",
		" platform:admin:user:created",
		// Metering's events (docs/metering-spec.md section 6) carry every
		// client's identifier: not an application's to bind.
		"platform:usage:statement:closed",
		"platform:usage:*:*",
	}
	for _, p := range refused {
		err := CheckBinding("orders", "sub-a", p)
		require.Error(t, err, p)
		ue := usecase.AsError(err)
		require.NotNil(t, ue, p)
		assert.Equal(t, usecase.KindValidation, ue.Kind, "a 400")
		assert.Equal(t, NotSubscribableCode, ue.Code)
	}
	allowed := []string{
		"platform:lifecycle:client:changed",
		"platform:iam:field-worker:suspended",
		"platform:iam:field-device:revoked",
		"platform:iam:field-session:revoked",
		"platform:mail:delivery:bounced",
		"orders:sales:order:created",
		"*:*:*:*",
		"platformer:x:y:z",
	}
	for _, p := range allowed {
		assert.NoError(t, CheckBinding("orders", "sub-a", p), p)
	}
	assert.NoError(t, CheckBinding(PlatformApplication, "sub-a", "platform:admin:client:*"),
		"the platform's own application is not confined")
}

func TestApplicationMayReceive(t *testing.T) {
	app, other, platform := new("orders"), new("billing"), new(PlatformApplication)
	cases := []struct {
		name     string
		sub      *string
		typ      string
		audience *string
		want     bool
	}{
		{"console subscription receives a platform event", nil, "platform:admin:client:suspended", nil, true},
		{"the platform's own subscription receives it", platform, "platform:admin:client:suspended", nil, true},
		{"an application's own events are not affected", app, "orders:sales:order:created", nil, true},
		{"an unaddressed platform event is withheld", app, "platform:admin:client:suspended", nil, false},
		{"one addressed to the application is delivered", app, "platform:lifecycle:client:changed", app, true},
		{"one addressed to another is withheld", app, "platform:lifecycle:client:changed", other, false},
		{"an unaddressed lifecycle announcement is withheld", app, "platform:lifecycle:client:changed", nil, false},
		{"an unaddressed field revocation (the record) is withheld", app, "platform:iam:field-worker:suspended", nil, false},
		{"a field revocation addressed to the application is delivered", app, "platform:iam:field-session:revoked", app, true},
		{"a field revocation addressed to another is withheld", app, "platform:iam:field-device:revoked", other, false},
		{"a console subscription receives the record", nil, "platform:iam:field-worker:suspended", nil, true},
		{"an unaddressed mail outcome is withheld", app, "platform:mail:delivery:bounced", nil, false},
		{"an addressed mail outcome is delivered", app, "platform:mail:delivery:bounced", app, true},
		{"a closed usage statement is withheld from an application", app, "platform:usage:statement:closed", nil, false},
		{"a console subscription (a billing system's) receives it", nil, "platform:usage:statement:closed", nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, ApplicationMayReceive(c.sub, c.typ, c.audience))
		})
	}
}
