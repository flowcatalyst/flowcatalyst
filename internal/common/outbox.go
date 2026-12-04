package common

// OutboxStatus stores the integer-coded status used by the historical
// outbox schema. Wire string is SCREAMING_SNAKE_CASE.
type OutboxStatus int

const (
	OutboxPending       OutboxStatus = 0
	OutboxSuccess       OutboxStatus = 1
	OutboxBadRequest    OutboxStatus = 2
	OutboxInternalError OutboxStatus = 3
	OutboxUnauthorized  OutboxStatus = 4
	OutboxForbidden     OutboxStatus = 5
	OutboxGatewayError  OutboxStatus = 6
	OutboxInProgress    OutboxStatus = 9
)

// Code returns the integer code (for DB storage).
func (s OutboxStatus) Code() int { return int(s) }

// FromOutboxCode maps an integer to OutboxStatus; unknown codes default to PENDING.
func FromOutboxCode(c int) OutboxStatus {
	switch c {
	case 0, 1, 2, 3, 4, 5, 6, 9:
		return OutboxStatus(c)
	default:
		return OutboxPending
	}
}

// IsRetryable reports whether this status will be retried by the outbox processor.
func (s OutboxStatus) IsRetryable() bool {
	// membership test: only the retryable members matter
	//exhaustive:ignore
	switch s {
	case OutboxInternalError, OutboxUnauthorized, OutboxGatewayError, OutboxInProgress:
		return true
	}
	return false
}

// IsTerminal reports whether this status will not be retried.
func (s OutboxStatus) IsTerminal() bool {
	// membership test: only the terminal members matter
	//exhaustive:ignore
	switch s {
	case OutboxSuccess, OutboxBadRequest, OutboxForbidden:
		return true
	}
	return false
}

// String returns the SCREAMING_SNAKE_CASE wire representation.
func (s OutboxStatus) String() string {
	switch s {
	case OutboxPending:
		return "PENDING"
	case OutboxSuccess:
		return "SUCCESS"
	case OutboxBadRequest:
		return "BAD_REQUEST"
	case OutboxInternalError:
		return "INTERNAL_ERROR"
	case OutboxUnauthorized:
		return "UNAUTHORIZED"
	case OutboxForbidden:
		return "FORBIDDEN"
	case OutboxGatewayError:
		return "GATEWAY_ERROR"
	case OutboxInProgress:
		return "IN_PROGRESS"
	default:
		return "PENDING"
	}
}

// OutboxItemType is the kind of payload an outbox row carries.
type OutboxItemType string

const (
	OutboxItemEvent       OutboxItemType = "EVENT"
	OutboxItemDispatchJob OutboxItemType = "DISPATCH_JOB"
	OutboxItemAuditLog    OutboxItemType = "AUDIT_LOG"
	// OutboxItemPush is a push to clients (docs/push-gateway-spec.md section 6.1): the push
	// gateway's POST /api/push/batch. Drainers must know it before any application writes one: an
	// older drainer posts an unknown type to the bare platform URL.
	OutboxItemPush OutboxItemType = "PUSH"
	// OutboxItemUsage is a usage record (docs/metering-spec.md section 3): POST /api/usage/batch,
	// which adds it to the platform's ledger and counters once. Drainers must know it before any
	// application writes one, as for PUSH.
	OutboxItemUsage OutboxItemType = "USAGE"
	// OutboxItemMail is an application's mail (docs/mail-spec.md section 3): POST /api/mail/batch,
	// which records it; the platform's controls decide whether each delivery goes out. Drainers
	// must know it before any application writes one, as for PUSH.
	OutboxItemMail OutboxItemType = "MAIL"
)

// AllOutboxItemTypes is the iterable set for type-aware polling loops.
var AllOutboxItemTypes = []OutboxItemType{OutboxItemEvent, OutboxItemDispatchJob, OutboxItemAuditLog, OutboxItemPush, OutboxItemUsage, OutboxItemMail}

// APIPath returns the platform endpoint that consumes this item type.
func (t OutboxItemType) APIPath() string {
	switch t {
	case OutboxItemEvent:
		return "/api/events/batch"
	case OutboxItemDispatchJob:
		return "/api/dispatch-jobs/batch"
	case OutboxItemAuditLog:
		return "/api/audit-logs/batch"
	case OutboxItemPush:
		return "/api/push/batch"
	case OutboxItemUsage:
		return "/api/usage/batch"
	case OutboxItemMail:
		return "/api/mail/batch"
	}
	return ""
}

// ParseOutboxItemType accepts case-insensitive plus hyphenated forms.
// Returns ok=false on unknown input.
func ParseOutboxItemType(s string) (OutboxItemType, bool) {
	switch s {
	case "EVENT":
		return OutboxItemEvent, true
	case "DISPATCH_JOB", "DISPATCHJOB", "DISPATCH-JOB":
		return OutboxItemDispatchJob, true
	case "AUDIT_LOG", "AUDITLOG", "AUDIT-LOG":
		return OutboxItemAuditLog, true
	case "PUSH":
		return OutboxItemPush, true
	case "USAGE":
		return OutboxItemUsage, true
	case "MAIL":
		return OutboxItemMail, true
	}
	return "", false
}
