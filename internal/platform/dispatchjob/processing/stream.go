package processing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/streamdispatch"
)

// maxStreamProcessBodyBytes bounds the JSON request body accepted by
// POST /api/dispatch/stream-process (SQS messages are <= 256 KiB, so 1 MiB
// gives generous headroom while protecting against oversized requests).
const maxStreamProcessBodyBytes = 1 << 20

type streamProcessRequest struct {
	MessageID     string                `json:"messageId"`
	StreamPayload *common.StreamPayload `json:"streamPayload"`
}

// streamStore is the internal materialization seam for /api/dispatch/stream-process.
// Production leaves h.streamStore nil and uses h.repo; unit tests inject a fake
// to verify zero DB calls on 2xx and exact materialized state on failure/hold.
type streamStore interface {
	MaterializePending(ctx context.Context, job *dispatchjob.DispatchJob) error
	MaterializeFailure(ctx context.Context, job *dispatchjob.DispatchJob, res deliveryResult, attempt *dispatchjob.Attempt) error
}

// serveStream handles POST /api/dispatch/stream-process — the stateless first-attempt
// delivery callback for STREAM event types.
//
// Happy path (2xx): delivers directly to the subscriber using cached credentials
// and returns {"ack": true} with ZERO Postgres reads/writes and ZERO S3 calls.
//
// Failure or hold: materializes the job into msg_dispatch_jobs (and msg_payloads
// when enabled), records attempt 1 for failed deliveries, advances status to
// PENDING (with scheduled_for backoff) or FAILED (for terminal 401/403/422-reject
// or exhausted retries), and returns {"ack": true} so the existing scheduler and
// Console own all retries, inspection, payload edit, and redrive.
//
// If Postgres materialization itself fails, answers 503 {"ack": false} so the
// queue redelivers rather than dropping the message.
func (h *Handler) serveStream(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req streamProcessRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxStreamProcessBodyBytes)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, processResponse{Ack: false, Message: "invalid json"})
		return
	}
	jobID := strings.TrimSpace(req.MessageID)
	if jobID == "" {
		writeJSON(w, http.StatusBadRequest, processResponse{Ack: false, Message: "messageId is required"})
		return
	}
	if req.StreamPayload == nil {
		writeJSON(w, http.StatusBadRequest, processResponse{Ack: false, Message: "streamPayload is required"})
		return
	}

	if h.verifier != nil {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		ok, previousKey := false, false
		if token != "" {
			ok, previousKey = h.verifier.Verify(jobID, token)
		}
		dispatchjob.ObserveCallbackAuth(dispatchjob.AuthEndpointProcess, ok, previousKey)
		if !ok {
			slog.Warn("dispatch stream-process: bad auth token", "job_id", jobID)
			writeJSON(w, http.StatusUnauthorized, processResponse{Ack: false, Message: "unauthorized"})
			return
		}
	}

	sp := req.StreamPayload
	maxDecoded := streamdispatch.DefaultMaxDecodedBytes
	if h.repo != nil && h.repo.MaxPayloadBytes() > 0 {
		maxDecoded = h.repo.MaxPayloadBytes()
	}
	rawPayload, err := streamdispatch.DecodePayload(sp.PayloadZstd, maxDecoded)
	if err != nil {
		slog.Warn("dispatch stream-process: invalid compressed payload", "job_id", jobID, "err", err)
		writeJSON(w, http.StatusBadRequest, processResponse{Ack: false, Message: "invalid streamPayload"})
		return
	}

	job := jobFromStreamPayload(jobID, sp, string(rawPayload))
	now := time.Now().UTC()

	// Past expiry (subscription maxAgeSeconds): drop without delivering and
	// without writing to Postgres.
	if job.ExpiresAt != nil && !now.Before(*job.ExpiresAt) {
		streamdispatch.ObserveExpired()
		slog.Info("stream dispatch expired", "job_id", jobID, "expires_at", job.ExpiresAt)
		writeJSON(w, http.StatusOK, processResponse{Ack: true, Message: "expired"})
		return
	}

	// If the dispatch pool was suspended/archived while the message was on the
	// queue, materialize to PENDING so nothing is lost.
	if job.DispatchPoolID != nil && *job.DispatchPoolID != "" && h.poolHeld != nil {
		held, err := h.poolHeld(ctx, *job.DispatchPoolID)
		if err != nil {
			slog.Error("dispatch stream-process: pool status check failed", "job_id", jobID, "err", err)
			unavailable(w, "pool check failed")
			return
		}
		if held {
			if err := h.materializeStreamPending(context.WithoutCancel(ctx), job); err != nil {
				slog.Error("dispatch stream-process: materialize held-pool job failed", "job_id", jobID, "err", err)
				unavailable(w, "materialize failed")
				return
			}
			streamdispatch.ObserveMaterializedHeld()
			slog.Info("stream dispatch held: pool suspended, materialized to PENDING",
				"job_id", jobID, "pool_id", *job.DispatchPoolID)
			writeJSON(w, http.StatusOK, processResponse{Ack: true, Message: "pool suspended"})
			return
		}
	}

	// If the subscription was held (paused or disabled, or its connection) while
	// the message was on the queue, materialize to PENDING so nothing is lost.
	if sp.SubscriptionID != "" && h.subHeld != nil {
		held, err := h.subHeld(ctx, sp.SubscriptionID)
		if err != nil {
			slog.Error("dispatch stream-process: subscription hold check failed", "job_id", jobID, "err", err)
			unavailable(w, "subscription check failed")
			return
		}
		if held {
			if err := h.materializeStreamPending(context.WithoutCancel(ctx), job); err != nil {
				slog.Error("dispatch stream-process: materialize held-subscription job failed", "job_id", jobID, "err", err)
				unavailable(w, "materialize failed")
				return
			}
			streamdispatch.ObserveMaterializedHeld()
			slog.Info("stream dispatch held: subscription held, materialized to PENDING",
				"job_id", jobID, "subscription_id", sp.SubscriptionID)
			writeJSON(w, http.StatusOK, processResponse{Ack: true, Message: "subscription held"})
			return
		}
	}

	// Not yet due (subscription delaySeconds): ask the router to hold the
	// message without touching Postgres.
	if job.NotBefore != nil && now.Before(*job.NotBefore) {
		at := *job.NotBefore
		if recheck := now.Add(notBeforeRecheck); recheck.Before(at) {
			at = recheck
		}
		deferredUntil(w, now, at, "not before "+job.NotBefore.UTC().Format(envelopeTime))
		return
	}

	// Run delivery on a context the router cannot cancel so a failure always
	// materializes cleanly.
	delivCtx := context.WithoutCancel(ctx)
	attempt := dispatchjob.NewAttempt(1)
	res := h.deliverWithGroup(delivCtx, job, sp.EventGroup)

	if res.success {
		streamdispatch.ObserveDelivered()
		slog.Debug("stream dispatch delivered", "job_id", jobID, "status", res.statusCode)
		writeJSON(w, http.StatusOK, processResponse{Ack: true})
		return
	}

	// First failure (retryable, deferred/429, or terminal): materialize into
	// msg_dispatch_jobs + msg_dispatch_job_attempts so the existing scheduler
	// and Console own all subsequent retries, inspection, and redrive.
	attempt.Request = res.request
	attempt.CompleteFailure(res.errMessage, res.errType, res.statusCodePtr(), res.body)

	if err := h.materializeStreamFailure(delivCtx, job, res, attempt); err != nil {
		slog.Error("dispatch stream-process: materialize failed delivery failed",
			"job_id", jobID, "err", err)
		unavailable(w, "materialize failed")
		return
	}
	streamdispatch.ObserveMaterializedFailed()
	writeJSON(w, http.StatusOK, processResponse{Ack: true})
}

func (h *Handler) materializeStreamPending(ctx context.Context, job *dispatchjob.DispatchJob) error {
	if h.streamStore != nil {
		return h.streamStore.MaterializePending(ctx, job)
	}
	if h.repo == nil {
		return errors.New("dispatch job repository not configured")
	}
	jobs := []dispatchjob.DispatchJob{*job}
	if h.repo.WritesPayloadTable() {
		for _, err := range h.repo.PreparePayloads(ctx, jobs) {
			if err != nil {
				return fmt.Errorf("prepare materialized payload: %w", err)
			}
		}
	}
	_, err := h.repo.Lifecycle().CreateBatch(ctx, jobs)
	return err
}

func (h *Handler) materializeStreamFailure(ctx context.Context, job *dispatchjob.DispatchJob, res deliveryResult, attempt *dispatchjob.Attempt) error {
	if h.streamStore != nil {
		return h.streamStore.MaterializeFailure(ctx, job, res, attempt)
	}
	if h.repo == nil {
		return errors.New("dispatch job repository not configured")
	}
	jobs := []dispatchjob.DispatchJob{*job}
	if h.repo.WritesPayloadTable() {
		for _, err := range h.repo.PreparePayloads(ctx, jobs) {
			if err != nil {
				return fmt.Errorf("prepare materialized payload: %w", err)
			}
		}
	}
	inserted, err := h.repo.Lifecycle().CreateBatch(ctx, jobs)
	if err != nil {
		return fmt.Errorf("insert materialized job: %w", err)
	}
	if len(inserted) == 0 {
		// Already materialized by an earlier delivery of the same queue
		// message: do not duplicate attempt 1 or overwrite its status.
		slog.Info("dispatch stream-process: job already materialized; skipping duplicate advance", "job_id", job.ID)
		return nil
	}
	if !h.advance(ctx, h.repo.RecordingAttempt(job.ID, attempt), job, 1, res, attempt) {
		return errors.New("advance materialized job failed")
	}
	return nil
}

func jobFromStreamPayload(jobID string, sp *common.StreamPayload, rawPayload string) *dispatchjob.DispatchJob {
	createdAt := sp.CreatedAt.UTC().Truncate(time.Microsecond)
	if createdAt.IsZero() {
		createdAt = time.Now().UTC().Truncate(time.Microsecond)
	}
	contentType := sp.ContentType
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	mode := sp.Mode
	if mode == "" {
		mode = common.DefaultDispatchMode
	}
	var meta []dispatchjob.Metadata
	if len(sp.Metadata) > 0 {
		meta = make([]dispatchjob.Metadata, len(sp.Metadata))
		for i, m := range sp.Metadata {
			meta[i] = dispatchjob.Metadata{Key: m.Key, Value: m.Value}
		}
	}
	source := sp.Source
	eventID := sp.EventID
	subID := sp.SubscriptionID
	payload := rawPayload

	return &dispatchjob.DispatchJob{
		ID:                 jobID,
		Source:             &source,
		Kind:               dispatchjob.KindEvent,
		Code:               sp.Code,
		Subject:            sp.Subject,
		EventID:            &eventID,
		CorrelationID:      sp.CorrelationID,
		Metadata:           meta,
		TargetURL:          sp.TargetURL,
		Protocol:           dispatchjob.ProtocolHTTPWebhook,
		Payload:            &payload,
		PayloadContentType: contentType,
		DataOnly:           sp.DataOnly,
		ServiceAccountID:   sp.ServiceAccountID,
		ClientID:           sp.ClientID,
		SubscriptionID:     &subID,
		ConnectionID:       sp.ConnectionID,
		Mode:               mode,
		DispatchPoolID:     sp.DispatchPoolID,
		MessageGroup:       sp.MessageGroup,
		Sequence:           sp.Sequence,
		TimeoutSeconds:     clampUint32(sp.TimeoutSeconds),
		Status:             common.DispatchPending,
		MaxRetries:         clampUint32(sp.MaxRetries),
		RetryStrategy:      dispatchjob.RetryExponentialBackoff,
		ScheduledFor:       sp.NotBefore,
		NotBefore:          sp.NotBefore,
		ExpiresAt:          sp.ExpiresAt,
		IdempotencyKey:     sp.IdempotencyKey,
		Queue:              sp.Queue,
		CreatedAt:          createdAt,
		UpdatedAt:          createdAt,
	}
}

func clampUint32(v int32) uint32 {
	if v <= 0 {
		return 0
	}
	return uint32(v)
}
