package processing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/streamdispatch"
)

type fakeVerifier struct{ accept string }

func (v fakeVerifier) Verify(jobID, token string) (bool, bool) {
	return token == v.accept+":"+jobID, false
}

type recordedMaterialization struct {
	pendingCalls int
	failureCalls int
	lastJob      *dispatchjob.DispatchJob
	lastResult   deliveryResult
	lastAttempt  *dispatchjob.Attempt
	err          error
}

func (r *recordedMaterialization) MaterializePending(_ context.Context, job *dispatchjob.DispatchJob) error {
	r.pendingCalls++
	r.lastJob = job
	return r.err
}

func (r *recordedMaterialization) MaterializeFailure(_ context.Context, job *dispatchjob.DispatchJob, res deliveryResult, attempt *dispatchjob.Attempt) error {
	r.failureCalls++
	r.lastJob = job
	r.lastResult = res
	r.lastAttempt = attempt
	return r.err
}

func makeStreamReq(t *testing.T, jobID string, sp *common.StreamPayload, token string) *http.Request {
	t.Helper()
	body, err := json.Marshal(streamProcessRequest{MessageID: jobID, StreamPayload: sp})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/dispatch/stream-process", bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func newTestStreamHandler(t *testing.T, store streamStore, verifier Verifier) *Handler {
	t.Helper()
	h := New(nil, verifier)
	// Allow loopback httptest subscriber targets in unit tests.
	h.client = &http.Client{Timeout: 5 * time.Second}
	h.streamStore = store
	return h
}

func TestStreamProcess_HappyPathZeroDBWrites(t *testing.T) {
	var gotAuth, gotSig, gotClient, gotEventType, gotJobID string
	var gotBody map[string]any
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotSig = r.Header.Get(signatureHeader)
		gotClient = r.Header.Get(clientHeader)
		gotEventType = r.Header.Get("X-Event-Type")
		gotJobID = r.Header.Get("X-Dispatch-Job-Id")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer sub.Close()

	store := &recordedMaterialization{}
	h := newTestStreamHandler(t, store, fakeVerifier{accept: "tok"}).
		WithDeliveryCredsResolver(func(context.Context, *dispatchjob.DispatchJob) (serviceaccount.OutboundCreds, error) {
			return serviceaccount.OutboundCreds{BearerToken: "sub-bearer", SigningSecret: "sub-secret"}, nil
		}).
		WithClientCodeResolver(func(_ context.Context, id string) (string, bool) {
			if id == "cli_1" {
				return "acme", true
			}
			return "", false
		})

	router := chi.NewRouter()
	h.Mount(router)

	encoded, err := streamdispatch.EncodePayload([]byte(`{"temp":21.5}`))
	require.NoError(t, err)
	clientID := "cli_1"
	sp := &common.StreamPayload{
		EventID:        "evt_1",
		Code:           "iot:sensor:temp:sampled",
		Source:         "iot:sensor",
		ClientID:       &clientID,
		SubscriptionID: "sub_1",
		TargetURL:      sub.URL,
		MaxRetries:     3,
		TimeoutSeconds: 10,
		CreatedAt:      time.Now().UTC(),
		Metadata:       []common.StreamMetadata{{Key: "sourceEventId", Value: "legacy-42"}},
		PayloadZstd:    encoded,
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, makeStreamReq(t, "0HZXY00000001", sp, "tok:0HZXY00000001"))

	require.Equal(t, http.StatusOK, rec.Code)
	var resp processResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.Ack)

	// Zero DB calls on 2xx happy path!
	assert.Zero(t, store.pendingCalls)
	assert.Zero(t, store.failureCalls)

	// Subscriber received signed webhook with client code.
	assert.Equal(t, "Bearer sub-bearer", gotAuth)
	assert.NotEmpty(t, gotSig)
	assert.Equal(t, "cli_1:acme", gotClient)
	assert.Equal(t, "iot:sensor:temp:sampled", gotEventType)
	assert.Equal(t, "0HZXY00000001", gotJobID)
	assert.Equal(t, "acme", gotBody["clientCode"])
	// The event's context data, carried on the stream payload, reaches the
	// subscriber in the envelope.
	assert.Equal(t, []any{map[string]any{"key": "sourceEventId", "value": "legacy-42"}}, gotBody["contextData"])
}

func TestStreamProcess_FirstFailureMaterializesAndAcks(t *testing.T) {
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer sub.Close()

	store := &recordedMaterialization{}
	h := newTestStreamHandler(t, store, fakeVerifier{accept: "tok"})
	router := chi.NewRouter()
	h.Mount(router)

	encoded, err := streamdispatch.EncodePayload([]byte(`{"temp":99}`))
	require.NoError(t, err)
	sp := &common.StreamPayload{
		EventID:        "evt_fail",
		Code:           "iot:sensor:temp:sampled",
		Source:         "iot:sensor",
		SubscriptionID: "sub_1",
		TargetURL:      sub.URL,
		MaxRetries:     3,
		TimeoutSeconds: 10,
		CreatedAt:      time.Now().UTC(),
		PayloadZstd:    encoded,
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, makeStreamReq(t, "0HZXY00000002", sp, "tok:0HZXY00000002"))

	require.Equal(t, http.StatusOK, rec.Code)
	var resp processResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.Ack)

	require.Equal(t, 1, store.failureCalls)
	assert.Zero(t, store.pendingCalls)
	require.NotNil(t, store.lastJob)
	assert.Equal(t, "0HZXY00000002", store.lastJob.ID)
	assert.JSONEq(t, `{"temp":99}`, *store.lastJob.Payload)
	require.NotNil(t, store.lastAttempt)
	assert.Equal(t, int32(1), store.lastAttempt.AttemptNumber)
	assert.False(t, store.lastAttempt.Success)
	require.NotNil(t, store.lastAttempt.ResponseCode)
	assert.Equal(t, http.StatusInternalServerError, *store.lastAttempt.ResponseCode)
}

func TestStreamProcess_MaterializeErrorReturns503Nack(t *testing.T) {
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer sub.Close()

	store := &recordedMaterialization{err: errors.New("postgres unreachable")}
	h := newTestStreamHandler(t, store, fakeVerifier{accept: "tok"})
	router := chi.NewRouter()
	h.Mount(router)

	encoded, err := streamdispatch.EncodePayload([]byte(`{"temp":1}`))
	require.NoError(t, err)
	sp := &common.StreamPayload{
		EventID:        "evt_dbdown",
		Code:           "iot:sensor:temp:sampled",
		Source:         "iot:sensor",
		SubscriptionID: "sub_1",
		TargetURL:      sub.URL,
		MaxRetries:     3,
		CreatedAt:      time.Now().UTC(),
		PayloadZstd:    encoded,
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, makeStreamReq(t, "0HZXY00000003", sp, "tok:0HZXY00000003"))

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var resp processResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.False(t, resp.Ack)
	assert.Equal(t, 1, store.failureCalls)
}

func TestStreamProcess_HeldSubscriptionMaterializesWithoutDelivering(t *testing.T) {
	delivered := false
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		delivered = true
		w.WriteHeader(http.StatusOK)
	}))
	defer sub.Close()

	store := &recordedMaterialization{}
	h := newTestStreamHandler(t, store, fakeVerifier{accept: "tok"}).
		WithSubscriptionHeldResolver(func(_ context.Context, subID string) (bool, error) {
			return subID == "sub_paused", nil
		})
	router := chi.NewRouter()
	h.Mount(router)

	encoded, err := streamdispatch.EncodePayload([]byte(`{"ok":true}`))
	require.NoError(t, err)
	sp := &common.StreamPayload{
		EventID:        "evt_paused",
		Code:           "iot:sensor:temp:sampled",
		Source:         "iot:sensor",
		SubscriptionID: "sub_paused",
		TargetURL:      sub.URL,
		CreatedAt:      time.Now().UTC(),
		PayloadZstd:    encoded,
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, makeStreamReq(t, "0HZXY00000004", sp, "tok:0HZXY00000004"))

	require.Equal(t, http.StatusOK, rec.Code)
	var resp processResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.Ack)
	assert.False(t, delivered, "must not deliver while the subscription is held")
	assert.Equal(t, 1, store.pendingCalls)
	assert.Zero(t, store.failureCalls)
}

func TestStreamProcess_BadAuthRejected(t *testing.T) {
	store := &recordedMaterialization{}
	h := newTestStreamHandler(t, store, fakeVerifier{accept: "tok"})
	router := chi.NewRouter()
	h.Mount(router)

	encoded, _ := streamdispatch.EncodePayload([]byte(`{}`))
	sp := &common.StreamPayload{EventID: "e", Code: "a:b:c:d", Source: "a:b", SubscriptionID: "s", TargetURL: "https://example.com", PayloadZstd: encoded}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, makeStreamReq(t, "0HZXY00000005", sp, "wrong"))

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Zero(t, store.pendingCalls)
	assert.Zero(t, store.failureCalls)
}

func TestStreamProcess_ExpiredDropsWithoutDBWrites(t *testing.T) {
	delivered := false
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		delivered = true
		w.WriteHeader(http.StatusOK)
	}))
	defer sub.Close()

	store := &recordedMaterialization{}
	h := newTestStreamHandler(t, store, nil)
	router := chi.NewRouter()
	h.Mount(router)

	encoded, _ := streamdispatch.EncodePayload([]byte(`{}`))
	past := time.Now().UTC().Add(-time.Minute)
	sp := &common.StreamPayload{
		EventID:        "evt_exp",
		Code:           "iot:sensor:temp:sampled",
		Source:         "iot:sensor",
		SubscriptionID: "sub_1",
		TargetURL:      sub.URL,
		ExpiresAt:      &past,
		PayloadZstd:    encoded,
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, makeStreamReq(t, "0HZXY00000006", sp, ""))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, delivered)
	assert.Zero(t, store.pendingCalls)
	assert.Zero(t, store.failureCalls)
}
