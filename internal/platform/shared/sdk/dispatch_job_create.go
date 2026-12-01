// dispatch_job_create.go hosts POST /api/dispatch-jobs — the singular
// SDK create.
// Registered chi-style alongside the batch endpoint (RegisterRoutes in
// dispatch_jobs_batch.go); the item is mapped through the SAME
// jobFromItem defaults and the SAME repository insert path as the batch.
package sdk

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// CreateDispatchJobRequest is the wire body for POST /api/dispatch-jobs.
// 1:1 with the Laravel SDK's
// Model\CreateDispatchJobRequest: required code/targetUrl/payload/
// serviceAccountId; metadata is a string map (the batch items carry the
// entity's [{key,value}] array instead).
type CreateDispatchJobRequest struct {
	Source             *string `json:"source,omitempty"`
	Kind               string  `json:"kind,omitempty"`
	Code               string  `json:"code"`
	Subject            *string `json:"subject,omitempty"`
	EventID            *string `json:"eventId,omitempty"`
	CorrelationID      *string `json:"correlationId,omitempty"`
	TargetURL          string  `json:"targetUrl"`
	Payload            *string `json:"payload,omitempty" required:"true"`
	PayloadContentType string  `json:"payloadContentType,omitempty"`
	DataOnly           bool    `json:"dataOnly,omitempty"`
	ServiceAccountID   *string `json:"serviceAccountId,omitempty" required:"true"`
	ClientID           *string `json:"clientId,omitempty"`
	// ClientCode is the client's identifier slug, resolved as on the batch
	// (ResolveJobClient).
	ClientCode     *string           `json:"clientCode,omitempty"`
	SubscriptionID *string           `json:"subscriptionId,omitempty"`
	Mode           string            `json:"mode,omitempty"`
	DispatchPoolID *string           `json:"dispatchPoolId,omitempty"`
	MessageGroup   *string           `json:"messageGroup,omitempty"`
	Sequence       *int32            `json:"sequence,omitempty"`
	TimeoutSeconds uint32            `json:"timeoutSeconds,omitempty"`
	MaxRetries     uint32            `json:"maxRetries,omitempty"`
	RetryStrategy  string            `json:"retryStrategy,omitempty"`
	IdempotencyKey *string           `json:"idempotencyKey,omitempty"`
	ExternalID     *string           `json:"externalId,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	// Queue is the job's own dispatch priority: DEFAULT or HIGH_PRIORITY,
	// matched ignoring case. Validated the same way a subscription's is —
	// anything else is a 400 naming the field. Omitted stays absent, never
	// silently DEFAULT (docs/spec/dispatch-job-priority.md R3).
	Queue *string `json:"queue,omitempty"`
	// Descriptor is what the job is, in words, for the dispatch-jobs grid
	// ("Notify Value of user logins"). Optional; a fanned-out job gets its
	// subscription's name here.
	Descriptor *string `json:"descriptor,omitempty" maxLength:"255"`
	// ConnectionID is the job's own connection, checked as on the batch
	// (JobConnections).
	ConnectionID *string `json:"connectionId,omitempty"`
	// ScheduledFor, ExpiresAt, DispatchPoolCode and ConnectionCode: as on the
	// batch item (BatchItem).
	ScheduledFor     *string `json:"scheduledFor,omitempty" doc:"Not delivered before this instant (RFC 3339)."`
	ExpiresAt        *string `json:"expiresAt,omitempty" doc:"Not delivered after this instant (RFC 3339); then EXPIRED. Must be after scheduledFor."`
	DispatchPoolCode *string `json:"dispatchPoolCode,omitempty" doc:"Dispatch pool by code when dispatchPoolId is absent: the job's client's pool of that code, else the platform-wide one."`
	ConnectionCode   *string `json:"connectionCode,omitempty" doc:"Connection by code when connectionId is absent: the job's application's connection of that code (its client's, else global), else a shared one."`
}

// CreatedResponse is the wire body for POST /api/dispatch-jobs: {id},
// matching the SDK's Model\CreatedResponse decode on 201.
type CreatedResponse struct {
	ID string `json:"id"`
}

// createOne handles POST /api/dispatch-jobs. Same permission + tenant
// guards as the batch; the wire contract makes
// code, targetUrl, payload and serviceAccountId required fields.
func (s *DispatchJobsBatchState) createOne(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWritePermission(ac, "platform:messaging:batch:dispatch-jobs-write"); err != nil {
		httperror.Write(w, err)
		return
	}

	var req CreateDispatchJobRequest
	if !decodeCapped(w, r, s.Repo.Payloads().PayloadRequestMaxBytes(), &req) {
		return
	}
	// The wire contract treats these as required — a missing one is a
	// 400 before any work happens.
	switch {
	case req.Code == "":
		httperror.Write(w, httperror.BadRequest("VALIDATION", "code is required"))
		return
	case req.TargetURL == "":
		httperror.Write(w, httperror.BadRequest("VALIDATION", "targetUrl is required"))
		return
	case netguard.Default.ValidateURL(req.TargetURL) != nil:
		httperror.Write(w, httperror.BadRequest("INVALID_TARGET_URL", "targetUrl "+netguard.Default.ValidateURL(req.TargetURL).Error()))
		return
	case req.Payload == nil:
		httperror.Write(w, httperror.BadRequest("VALIDATION", "payload is required"))
		return
	case req.ServiceAccountID == nil:
		httperror.Write(w, httperror.BadRequest("VALIDATION", "serviceAccountId is required"))
		return
	}

	// Tenant guard — same rule as the batch loop, clientCode included.
	clientID, err := ResolveJobClient(r.Context(), ac, NewClientCodes(s.Clients), req.ClientID, req.ClientCode)
	if err != nil {
		httperror.Write(w, err)
		return
	}

	// Delegate through the batch item mapping so the singular create and a
	// batch-of-1 persist identically, then layer on the fields only the
	// singular contract carries (retryStrategy, idempotencyKey, metadata map).
	j, err := jobFromItem(BatchItem{
		ExternalID:         req.ExternalID,
		Kind:               req.Kind,
		Code:               req.Code,
		Source:             req.Source,
		Subject:            req.Subject,
		TargetURL:          req.TargetURL,
		Payload:            req.Payload,
		PayloadContentType: req.PayloadContentType,
		DataOnly:           req.DataOnly,
		EventID:            req.EventID,
		CorrelationID:      req.CorrelationID,
		ClientID:           clientID,
		SubscriptionID:     req.SubscriptionID,
		ServiceAccountID:   req.ServiceAccountID,
		DispatchPoolID:     req.DispatchPoolID,
		MessageGroup:       req.MessageGroup,
		Mode:               req.Mode,
		TimeoutSeconds:     req.TimeoutSeconds,
		MaxRetries:         req.MaxRetries,
		Queue:              req.Queue,
		Descriptor:         req.Descriptor,
		IdempotencyKey:     req.IdempotencyKey,
		ScheduledFor:       req.ScheduledFor,
		ExpiresAt:          req.ExpiresAt,
	})
	if err != nil {
		httperror.Write(w, err)
		return
	}
	pools := s.newJobPools()
	if err := pools.resolveCode(r.Context(), &j, req.DispatchPoolCode); err != nil {
		httperror.Write(w, err)
		return
	}
	if j.ServiceAccountID, err = s.resolveJobServiceAccount(r.Context(), j.ServiceAccountID); err != nil {
		httperror.Write(w, err)
		return
	}
	if req.Sequence != nil {
		// Pointer on the singular DTO so an explicit `"sequence": 0` is
		// honored (the batch's value-typed field coerces 0 → default 99).
		j.Sequence = *req.Sequence
	}
	// req.RetryStrategy is wire input, not internal state: an unrecognised
	// (non-empty) value is a caller error (400 VALIDATION), not a silent
	// coercion to exponential — X-06's write-boundary rejection. Empty (the
	// field omitted) is the documented "unspecified" case and keeps the
	// jobFromItem default (exponential).
	if req.RetryStrategy != "" {
		retry, ok := dispatchjob.ParseRetryStrategy(req.RetryStrategy)
		if !ok {
			httperror.Write(w, httperror.BadRequest("INVALID_RETRY_STRATEGY",
				fmt.Sprintf("unknown retry strategy %q; must be immediate, fixed, or exponential", req.RetryStrategy)))
			return
		}
		j.RetryStrategy = retry
	}
	j.Metadata = metadataFromMap(req.Metadata)

	// Application confinement (application-scoped callers only).
	msg, err := s.checkJobApplication(r.Context(), ac, NewAppScope(s.Apps), map[string]string{}, &j)
	if err != nil {
		httperror.Write(w, err)
		return
	}
	if msg != "" {
		httperror.Write(w, httperror.Forbidden(msg))
		return
	}
	if err := s.newJobConnections().ApplyRef(r.Context(), &j, req.ConnectionID, req.ConnectionCode); err != nil {
		httperror.Write(w, err)
		return
	}
	if err := pools.check(r.Context(), &j); err != nil {
		httperror.Write(w, err)
		return
	}

	// The payload: held to the largest payload whether or not the payload
	// table is written (400 PAYLOAD_TOO_LARGE), then, when it is, prepared
	// before the insert's transaction (400 PAYLOAD_TOO_LARGE /
	// PAYLOAD_NOT_TEXT, 503 PAYLOAD_STORE_UNAVAILABLE).
	if err := checkJobPayloadSize(s.Repo, &j); err != nil {
		writePayloadError(w, err)
		return
	}
	jobs := []dispatchjob.DispatchJob{j}
	if err := s.Repo.PreparePayloads(r.Context(), jobs)[0]; err != nil {
		if !writePayloadError(w, err) {
			httperror.Write(w, usecase.Internal("REPO", "insert failed", err))
		}
		return
	}
	// idempotencyKey: a repeat answers the first job's id (InsertBatchKeyed).
	ids, err := s.Repo.InsertBatchKeyed(r.Context(), jobs)
	if err != nil {
		httperror.Write(w, usecase.Internal("REPO", "insert failed", err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(CreatedResponse{ID: ids[0]})
}

// metadataFromMap converts the singular contract's string map into the
// entity's [{key,value}] slice, key-sorted for a deterministic stored
// order (the contract leaves map order unspecified).
func metadataFromMap(m map[string]string) []dispatchjob.Metadata {
	if len(m) == 0 {
		return nil
	}
	keys := slices.Sorted(maps.Keys(m))
	out := make([]dispatchjob.Metadata, 0, len(keys))
	for _, k := range keys {
		out = append(out, dispatchjob.Metadata{Key: k, Value: m[k]})
	}
	return out
}
