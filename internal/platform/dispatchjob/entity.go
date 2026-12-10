// Package dispatchjob holds the dispatch-job entity and repository.
//
// Per docs/conventions.md §3, this subdomain is an infrastructure-
// processing path: dispatch jobs are written directly (via ingest +
// router status transitions + stream fan-out) rather than through use
// cases. We expose entity types + a repository with direct read methods and
// the Lifecycle (lifecycle.go), which is the ONLY writer of msg_dispatch_jobs
// and its status column (enforced by lifecycle_enforce_test.go). Ingest, fan-out,
// the delivery callback, the scheduler, stale recovery, the reaper and the
// settled hook call the Lifecycle directly: no UoW commits, no DomainEvents.
//
// Human-initiated dispatch-job actions (resend, cancel, complete) DO go
// through use cases, whose persisters (operator_persist.go) call the Lifecycle
// inside the unit of work's transaction.
package dispatchjob

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
)

// Kind is EVENT or TASK.
type Kind string

const (
	KindEvent Kind = "EVENT"
	KindTask  Kind = "TASK"
)

// ParseKind parses a stored/wire kind value. Returns ok=false for anything
// other than EVENT or TASK — callers MUST reject on ok=false rather than
// coerce an unrecognised value to EVENT (X-06: a loud read/write error,
// never a silent default). Empty (wire field omitted) is also ok=false;
// callers that treat an absent kind as "default to EVENT" must branch on
// emptiness themselves before calling this, same as
// common.ParseDispatchMode's empty-means-unspecified case — see
// internal/platform/shared/sdk/dispatch_jobs_batch.go's jobFromItem.
// Follows the (T, bool) shape of common.ParseOutboxItemType.
func ParseKind(s string) (Kind, bool) {
	switch Kind(s) {
	case KindEvent, KindTask:
		return Kind(s), true
	default:
		return "", false
	}
}

// Protocol identifies the delivery transport. Currently HTTP_WEBHOOK only.
type Protocol string

const ProtocolHTTPWebhook Protocol = "HTTP_WEBHOOK"

// RetryStrategy controls backoff between attempts.
type RetryStrategy string

const (
	RetryImmediate          RetryStrategy = "immediate"
	RetryFixed              RetryStrategy = "fixed"
	RetryExponentialBackoff RetryStrategy = "exponential"
)

// ParseRetryStrategy parses a stored/wire retry-strategy value. IMMEDIATE
// and FIXED_DELAY are accepted legacy aliases of immediate/fixed — not
// just wire input, but real values retry_strategy has held. Returns
// ok=false for anything else — callers MUST reject on ok=false rather
// than coerce an unrecognised value to exponential (X-06: a loud
// read/write error, never a silent default). Empty (wire field omitted,
// or the nullable column unset) is also ok=false; callers that treat
// absence as "default to exponential" must branch on that themselves
// before calling this — see
// internal/platform/shared/sdk/dispatch_job_create.go's createOne.
// Follows the (T, bool) shape of common.ParseOutboxItemType.
func ParseRetryStrategy(s string) (RetryStrategy, bool) {
	switch s {
	case "immediate", "IMMEDIATE":
		return RetryImmediate, true
	case "fixed", "FIXED_DELAY":
		return RetryFixed, true
	case "exponential":
		return RetryExponentialBackoff, true
	default:
		return "", false
	}
}

// ErrorType classifies an attempt's failure.
type ErrorType string

const (
	ErrorConnection ErrorType = "CONNECTION"
	ErrorTimeout    ErrorType = "TIMEOUT"
	ErrorHTTPError  ErrorType = "HTTP_ERROR"
	ErrorValidation ErrorType = "VALIDATION"
	ErrorUnknown    ErrorType = "UNKNOWN"
)

// ParseErrorType parses a stored error-type value. Returns ok=false for
// anything other than the five known constants — callers MUST reject on
// ok=false rather than coerce an unrecognised value to UNKNOWN (X-06: a
// loud read error, never a silent default). Follows the (T, bool) shape
// of common.ParseOutboxItemType.
func ParseErrorType(s string) (ErrorType, bool) {
	switch ErrorType(s) {
	case ErrorConnection, ErrorTimeout, ErrorHTTPError, ErrorValidation, ErrorUnknown:
		return ErrorType(s), true
	default:
		return "", false
	}
}

// Metadata is one key/value tag attached to a DispatchJob. The schema
// stores the slice as JSONB; the
// SDK wire format is an array — `map[string]string` would serialize as
// a JSON object and break drop-in parity.
type Metadata struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Limits on a job's metadata and on an event's context data, which fan-out
// copies onto every job the event raises and the delivery envelope carries as
// contextData: at most MaxMetadataEntries entries, each key at most
// MaxMetadataKeyLen characters and each value at most MaxMetadataValueLen.
// A function's dispatch and event ingest (owner ruling 2026-12-10) both hold
// them.
const (
	MaxMetadataEntries  = 50
	MaxMetadataKeyLen   = 100
	MaxMetadataValueLen = 1000
)

// MetadataEntryTooLong reports whether key or value is over its limit,
// counted in characters (Unicode code points).
func MetadataEntryTooLong(key, value string) bool {
	return utf8.RuneCountInString(key) > MaxMetadataKeyLen || utf8.RuneCountInString(value) > MaxMetadataValueLen
}

// Attempt records one delivery attempt against a job. Stored in
// msg_dispatch_job_attempts (separate table, partitioned monthly).
//
// `Success` is exposed on the wire but
// persisted as the schema's `status` column (`SUCCESS` / `FAILURE`).
type Attempt struct {
	AttemptNumber  int32      `json:"attemptNumber"`
	AttemptedAt    time.Time  `json:"attemptedAt"`
	CompletedAt    *time.Time `json:"completedAt,omitempty"`
	DurationMillis *int64     `json:"durationMillis,omitempty"`
	ResponseCode   *int       `json:"responseCode,omitempty"`
	ResponseBody   *string    `json:"responseBody,omitempty"`
	Success        bool       `json:"success"`
	ErrorMessage   *string    `json:"errorMessage,omitempty"`
	ErrorType      *ErrorType `json:"errorType,omitempty"`
	// Request is what was sent on this attempt (see RequestSummary). nil on
	// attempts recorded before it existed.
	Request *RequestSummary `json:"request,omitempty"`
}

// NewAttempt constructs a started attempt.
func NewAttempt(n int32) *Attempt {
	return &Attempt{AttemptNumber: n, AttemptedAt: time.Now().UTC()}
}

// CompleteSuccess records a 2xx outcome and bumps duration.
func (a *Attempt) CompleteSuccess(status int, body *string) {
	now := time.Now().UTC()
	a.CompletedAt = &now
	d := now.Sub(a.AttemptedAt).Milliseconds()
	a.DurationMillis = &d
	a.ResponseCode = &status
	a.ResponseBody = body
	a.Success = true
}

// CompleteFailure records an error outcome. errType is optional — the
// processing handler's two cooperative-deferral outcomes (2xx ack=false,
// and HTTP 429) route through this same non-success path but carry no real
// error type (a deferral isn't an error), so they call this with the zero
// value. ErrorType is only set on the attempt when errType is non-empty:
// blindly storing the zero value here (as this used to) round-trips it as
// the literal empty string, which migration 052's CHECK constraint on
// msg_dispatch_job_attempts.error_type now rejects outright (X-06:
// discovered by that constraint's own integration tests — a genuine
// pre-existing defect the ruling surfaced, not a change in behaviour it
// demanded: NULL was always the correct value for "no error type").
//
// body is the subscriber's response body, kept exactly as on success: a
// failed delivery's answer is the one an operator needs to read ("Invalid
// webhook signature."), and until 2026-09-22 it was the one that was
// dropped.
func (a *Attempt) CompleteFailure(msg string, errType ErrorType, status *int, body *string) {
	now := time.Now().UTC()
	a.CompletedAt = &now
	d := now.Sub(a.AttemptedAt).Milliseconds()
	a.DurationMillis = &d
	a.ResponseCode = status
	a.ResponseBody = body
	a.ErrorMessage = &msg
	if errType != "" {
		a.ErrorType = &errType
	}
	a.Success = false
}

// RequestSummary is what the platform SENT on an attempt, recorded beside
// the subscriber's answer so a rejection can be read against the request
// that earned it — without a database archaeology session (2026-09-22).
// Never carries a secret: the signing account's code, not its key; the
// header names, not their values.
type RequestSummary struct {
	// SignedBy is the code of the service account whose credentials were
	// used; empty when the delivery went out bare.
	SignedBy string `json:"signedBy,omitempty"`
	// Signature / Bearer say which of the two credential headers were sent.
	Signature bool `json:"signature"`
	Bearer    bool `json:"bearer"`
	// Timestamp is the X-FlowCatalyst-Timestamp value the signature covers.
	Timestamp string `json:"timestamp,omitempty"`
	// Headers are the names of every header sent, sorted.
	Headers []string `json:"headers,omitempty"`
	// UnsignedReason is why no credentials were attached, when none were.
	UnsignedReason string `json:"unsignedReason,omitempty"`
	// Target is the URL the request went to.
	Target string `json:"target,omitempty"`
}

// DispatchJob is the aggregate. Lives in msg_dispatch_jobs (write side)
// and msg_dispatch_jobs_read (denormalized read side maintained by
// the stream processor). Field set + JSON shape are pinned by the SDK
// drop-in wire contract.
type DispatchJob struct {
	ID                 string                `json:"id"`
	ExternalID         *string               `json:"externalId,omitempty"`
	Kind               Kind                  `json:"kind"`
	Code               string                `json:"code"`
	Source             *string               `json:"source,omitempty"`
	Subject            *string               `json:"subject,omitempty"`
	TargetURL          string                `json:"targetUrl"`
	Protocol           Protocol              `json:"protocol"`
	Payload            *string               `json:"payload,omitempty"`
	PayloadContentType string                `json:"payloadContentType"`
	DataOnly           bool                  `json:"dataOnly"`
	EventID            *string               `json:"eventId,omitempty"`
	CorrelationID      *string               `json:"correlationId,omitempty"`
	ClientID           *string               `json:"clientId,omitempty"`
	SubscriptionID     *string               `json:"subscriptionId,omitempty"`
	ServiceAccountID   *string               `json:"serviceAccountId,omitempty"`
	DispatchPoolID     *string               `json:"dispatchPoolId,omitempty"`
	MessageGroup       *string               `json:"messageGroup,omitempty"`
	Mode               common.DispatchMode   `json:"mode"`
	Sequence           int32                 `json:"sequence"`
	TimeoutSeconds     uint32                `json:"timeoutSeconds"`
	SchemaID           *string               `json:"schemaId,omitempty"`
	MaxRetries         uint32                `json:"maxRetries"`
	RetryStrategy      RetryStrategy         `json:"retryStrategy"`
	Status             common.DispatchStatus `json:"status"`
	AttemptCount       int32                 `json:"attemptCount"`
	LastError          *string               `json:"lastError,omitempty"`
	Attempts           []Attempt             `json:"attempts,omitempty"`
	Metadata           []Metadata            `json:"metadata,omitempty"`
	IdempotencyKey     *string               `json:"idempotencyKey,omitempty"`
	// Queue is the job's OWN dispatch priority claim — DEFAULT or
	// HIGH_PRIORITY, matched ignoring case, same shape as
	// msg_subscriptions.queue. Nil/absent is the legacy state, not an
	// error: resolution falls through to the subscription, exactly as
	// before this field existed (see dispatchqueue.ForJob). Set at
	// ingest — either directly (POST /api/dispatch-jobs(/batch)) or
	// copied verbatim from the raising subscription by fan-out — and
	// never mutated afterward, so a job's priority stays stable even if
	// the subscription is later edited or deleted.
	// (docs/spec/dispatch-job-priority.md R1/R2)
	Queue *string `json:"queue,omitempty"`
	// Descriptor is the descriptor stored on the row: a directly created job
	// may supply one, and jobs the event fan-out raised before 2026-12 carry
	// their subscription's name. The fan-out no longer writes it: the
	// console names a job at read time (dispatchjobdescriptor.Labeler: the
	// subscription's name, else the descriptor catalogue's name for the
	// code, else this, else the code).
	Descriptor *string `json:"descriptor,omitempty"`
	// ConnectionID is the connection the job is delivered through, when the
	// job names one itself: a function's fn.dispatch always does (its
	// subscription-less job has no other route to a connection), and an SDK
	// create may (connectionId on POST /api/dispatch-jobs(/batch), checked by
	// sdk.JobConnections). Pausing the connection holds the job PENDING, and
	// for a job with no subscription the connection's service account signs
	// its delivery. Nil for every other job, whose connection (if any) is its
	// subscription's. Not on the job's API representation.
	ConnectionID *string    `json:"connectionId,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	ScheduledFor *time.Time `json:"scheduledFor,omitempty"`
	// ExpiresAt is the instant after which the job is no longer delivered:
	// the delivery callback marks a job reached after it EXPIRED instead of
	// delivering it. Set directly by an SDK create, or by the event fan-out as
	// created_at + the raising subscription's maxAgeSeconds. Nil = no limit.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// NotBefore is the earliest instant the job may be delivered: the event
	// fan-out sets it to created_at + the raising subscription's delaySeconds
	// (nil when that is zero). The delivery callback hands a job reached
	// earlier back to the router with the time to come back. Not on the job's
	// API representation.
	NotBefore      *time.Time `json:"-"`
	LastAttemptAt  *time.Time `json:"lastAttemptAt,omitempty"`
	CompletedAt    *time.Time `json:"completedAt,omitempty"`
	DurationMillis *int64     `json:"durationMillis,omitempty"`

	// StoredPayload is the msg_payloads row the job's payload_id names
	// (docs/payload-offload-design.md, section 10), as the read joined it;
	// nil for a job of the legacy shape, whose payload is the payload column
	// (Payload). When it is set and the payload was held in the database,
	// Payload holds its data as read. When it was offloaded, Payload is nil
	// until Repository.ResolvePayload reads it from the payload store: a read
	// never calls the store by itself. Not on the API.
	StoredPayload *payloadstore.Stored `json:"-"`
	// PayloadUnavailable is set by Repository.ResolvePayloadForView when a
	// read of one job could not produce its payload (the store failed, or the
	// payload is missing): Payload stays nil and the job is still returned.
	PayloadUnavailable bool `json:"-"`
	// NewPayload is the msg_payloads row a writer prepared for the job's
	// payload (Repository.PreparePayloads, the payload edit), to be inserted
	// with the job: the job is then written with payload_id and no payload
	// column. nil: the job is written in the legacy shape, its payload in
	// Payload. Prepared before any transaction opens, so the store is never
	// called inside one. Not on the API.
	NewPayload *payloadstore.Row `json:"-"`
}

// PayloadLength is the payload's length in bytes: the payload row's size for a
// job of the new shape (whether or not its payload has been read), the length
// of the payload column for a legacy one, 0 when there is none.
func (j *DispatchJob) PayloadLength() int {
	if j.StoredPayload != nil {
		return j.StoredPayload.Size
	}
	if j.Payload == nil {
		return 0
	}
	return len(*j.Payload)
}

// PayloadOffloaded reports whether the job's payload is in the payload store
// and has not been read: Payload is nil although the job has a payload.
func (j *DispatchJob) PayloadOffloaded() bool {
	return j.Payload == nil && j.StoredPayload != nil && j.StoredPayload.Offloaded()
}

// payloadUnread reports whether the job's payload must still be produced by
// Repository.ResolvePayload: a job of the new shape whose payload row did not
// hold the bytes (offloaded, or the row was not found).
func (j *DispatchJob) payloadUnread() bool {
	return j.Payload == nil && j.StoredPayload != nil
}

// PayloadJSON returns the payload parsed as JSON when ContentType is
// application/json, otherwise the literal bytes. Convenience for the
// router and read APIs.
func (j *DispatchJob) PayloadJSON() (json.RawMessage, error) {
	if j.Payload == nil {
		return nil, nil
	}
	return json.RawMessage(*j.Payload), nil
}

// IDStr satisfies usecase.HasID, so DispatchJob can be committed through the
// use-case envelope (operations/) — see the package doc: human-initiated
// actions (cancel, complete, resend) go through use cases; router-driven
// infra writes (ClaimForDelivery, ...) are direct Lifecycle calls.
func (j DispatchJob) IDStr() string { return j.ID }

// Cancel flips a FAILED job to CANCELLED — an operator override for a
// stuck/failed job that isn't worth retrying. The FAILED-only guard lives in
// the operation's Execute (operations/shared.go), not here; the entity just
// applies the transition.
func (j *DispatchJob) Cancel() {
	now := time.Now().UTC()
	j.Status = common.DispatchCancelled
	j.CompletedAt = &now
	j.UpdatedAt = now
}

// Complete flips a FAILED job to COMPLETED — an operator override recording
// that the job was actually delivered/handled out of band (verified
// manually, or via a side channel) and should stop reading as a failure.
func (j *DispatchJob) Complete() {
	now := time.Now().UTC()
	j.Status = common.DispatchCompleted
	j.CompletedAt = &now
	j.UpdatedAt = now
}

// ResetToPending puts the job back at PENDING for a fresh delivery cycle:
// clears scheduled_for (immediate eligibility), zeroes attempt_count (a full
// retry budget again), and clears the terminal stamps and the expiry. reason, when non-nil,
// is recorded in LastError so an operator can see why the job is back at
// PENDING — used by the router-settled hook and the stranded-sibling reaper
// (see the settled package and reaper.go). A nil reason clears LastError
// instead: the operator Resend path carries no reason of its own, mirroring
// the pre-envelope Requeue's behaviour of unconditionally clearing it.
func (j *DispatchJob) ResetToPending(reason *string) {
	j.Status = common.DispatchPending
	j.ScheduledFor = nil
	j.AttemptCount = 0
	j.CompletedAt = nil
	j.DurationMillis = nil
	// The lifecycle's operator reset clears expires_at too (see resetForRetry).
	j.ExpiresAt = nil
	j.LastError = reason
	j.UpdatedAt = time.Now().UTC()
}
