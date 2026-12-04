// Package platformevents decides which of the platform's own events an
// application's subscription may bind and receive (docs/client-lifecycle-spec.md
// section 4.5, decision D9, the owner's ruling of 2026-12-04).
//
// The platform's events (type code `platform:…`) describe every client and every
// application: names, suspension reasons, notes, users, roles. An application's
// subscription (one with an application code: made by the subscription sync or by
// a function's wiring) receives one only when it is addressed to that application
// (msg_events.audience_application_code), or when its type is on the short list of
// types delivered unaddressed. A subscription with no application code is made in
// the console by an operator and keeps receiving every platform event; so does a
// subscription of the platform's own application.
//
// Both rules are here so the fan-out, the subscription sync and the function wiring
// cannot disagree.
package platformevents

import (
	"strings"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// PlatformApplication is the code of the platform's own application; its
// subscriptions are not confined.
const PlatformApplication = "platform"

// NotSubscribableCode is the error code of a refused binding.
const NotSubscribableCode = "PLATFORM_EVENT_TYPE_NOT_SUBSCRIBABLE"

// Bindable lists the platform event types an application's subscription may
// bind, each by its exact code (a wildcard over platform types is refused), and
// why it is here:
//
//   - platform:lifecycle:client:changed: the client lifecycle's announcement
//     (section 4). Written addressed to one application; carries the client id only.
//   - platform:iam:field-worker:suspended, platform:iam:field-device:revoked,
//     platform:iam:field-session:revoked: the framework's OnFieldRevocation ends
//     the push streams of a suspended worker, a revoked device or a revoked session
//     (framework go/flowcatalyst/field.go, contract section 15.7). Delivered
//     unaddressed today: see [DeliveredUnaddressed].
//   - platform:mail:delivery:{sent,delivered,bounced,complained,dropped},
//     platform:mail:type:{paused,resumed}: the outcomes of an application's own
//     mail, which the framework's OnMailOutcomes subscribes to (framework
//     go/flowcatalyst/mail.go, mail contract section 9). The platform does not
//     emit them yet; when it does, it writes each addressed to the application that
//     sent the mail, so an unaddressed one is never delivered.
var Bindable = map[string]bool{
	"platform:lifecycle:client:changed":   true,
	"platform:iam:field-worker:suspended": true,
	"platform:iam:field-device:revoked":   true,
	"platform:iam:field-session:revoked":  true,
	"platform:mail:delivery:sent":         true,
	"platform:mail:delivery:delivered":    true,
	"platform:mail:delivery:bounced":      true,
	"platform:mail:delivery:complained":   true,
	"platform:mail:delivery:dropped":      true,
	"platform:mail:type:paused":           true,
	"platform:mail:type:resumed":          true,
}

// DeliveredUnaddressed lists the platform event types an application's
// subscription receives without an audience: the three field revocations, which
// the platform writes once per worker, device or session and does not address.
// Every application that binds them receives every client's revocations (worker,
// device and session ids, the client id, the worker code, a reason code): a
// known gap, decision D11 (address them to the applications the worker or device
// is granted). Every other platform type reaches an application only addressed.
var DeliveredUnaddressed = map[string]bool{
	"platform:iam:field-worker:suspended": true,
	"platform:iam:field-device:revoked":   true,
	"platform:iam:field-session:revoked":  true,
}

// IsPlatformPattern reports whether a binding pattern names the platform's
// events: its first segment is `platform`. A pattern whose first segment is `*`
// is not refused; the fan-out rule ([ApplicationMayReceive]) keeps platform
// events from it.
func IsPlatformPattern(pattern string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(pattern), ":")
	return first == PlatformApplication
}

// CheckBinding refuses a binding of an application's subscription to a platform
// event type that is not [Bindable], with a 400 PLATFORM_EVENT_TYPE_NOT_SUBSCRIBABLE.
// appCode is the subscription's application code; the platform's own application
// is not confined.
func CheckBinding(appCode, subscriptionCode, pattern string) error {
	if appCode == PlatformApplication || !IsPlatformPattern(pattern) || Bindable[strings.TrimSpace(pattern)] {
		return nil
	}
	return usecase.Validation(NotSubscribableCode,
		"Subscription '"+subscriptionCode+"': the platform's event type '"+pattern+
			"' cannot be subscribed to by an application (allowed: platform:lifecycle:client:changed, "+
			"the field revocations and the mail outcomes, each by its exact code)")
}

// ApplicationMayReceive is the fan-out's rule for a platform event: a
// subscription with no application code, or of the platform's own application,
// receives it as before; an application's subscription receives it only when it
// is addressed to that application or its type is [DeliveredUnaddressed]. An
// event that is not the platform's is not affected. The audience rule itself
// (an addressed event reaches only its application) is the fan-out's
// matchesAudience, applied as well.
func ApplicationMayReceive(subscriptionApp *string, eventType string, audience *string) bool {
	if subscriptionApp == nil || *subscriptionApp == PlatformApplication || !IsPlatformPattern(eventType) {
		return true
	}
	if audience != nil {
		return *audience == *subscriptionApp
	}
	return DeliveredUnaddressed[eventType]
}
