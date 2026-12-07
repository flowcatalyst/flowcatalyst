package streamdispatch_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/streamdispatch"
)

type fakeProvider struct {
	streamTypes map[string]struct{}
	subs        []streamdispatch.Subscription
	pausedSubs  map[string]struct{}
	heldPools   map[string]bool
	poolCodes   map[string]string
}

func (f *fakeProvider) StreamEventTypes(context.Context) (map[string]struct{}, error) {
	return f.streamTypes, nil
}
func (f *fakeProvider) ActiveSubscriptions(context.Context) ([]streamdispatch.Subscription, error) {
	return f.subs, nil
}
func (f *fakeProvider) PausedSubscriptions(context.Context) (map[string]struct{}, error) {
	return f.pausedSubs, nil
}
func (f *fakeProvider) IsPoolHeld(_ context.Context, poolID string) (bool, error) {
	return f.heldPools[poolID], nil
}
func (f *fakeProvider) ResolvePoolCode(_ context.Context, poolID, clientID string) string {
	if c, ok := f.poolCodes[poolID+":"+clientID]; ok {
		return c
	}
	return "platform-DEFAULT-POOL"
}

type fakePublisher struct {
	items       []scheduler.PublishItem
	unpublished []string
	err         error
}

func (f *fakePublisher) Publish(_ context.Context, items []scheduler.PublishItem) ([]string, error) {
	f.items = append(f.items, items...)
	return f.unpublished, f.err
}

type fakeMaterializer struct {
	jobs []dispatchjob.DispatchJob
	err  error
}

func (f *fakeMaterializer) Materialize(_ context.Context, jobs []dispatchjob.DispatchJob) error {
	if f.err != nil {
		return f.err
	}
	f.jobs = append(f.jobs, jobs...)
	return nil
}

type fakeSigner struct{}

func (fakeSigner) Sign(jobID string) string { return "sig:" + jobID }

func strPtr(s string) *string { return &s }

func TestCodecRoundTripAndLimit(t *testing.T) {
	raw := []byte(`{"lat":-33.8688,"lng":151.2093,"speed":62.5}`)
	encoded, err := streamdispatch.EncodePayload(raw)
	require.NoError(t, err)
	require.NotEmpty(t, encoded)

	decoded, err := streamdispatch.DecodePayload(encoded, 1024)
	require.NoError(t, err)
	assert.Equal(t, raw, decoded)

	_, err = streamdispatch.DecodePayload(encoded, 10)
	require.ErrorIs(t, err, streamdispatch.ErrPayloadTooLarge)
}

func TestStreamEndpointFromProcessing(t *testing.T) {
	assert.Equal(t, "http://platform:8080/api/dispatch/stream-process",
		streamdispatch.StreamEndpointFromProcessing("http://platform:8080/api/dispatch/process"))
	assert.Equal(t, "https://fc.internal/api/dispatch/stream-process",
		streamdispatch.StreamEndpointFromProcessing("https://fc.internal/api/dispatch/process"))
	assert.Equal(t, "http://localhost:8080/api/dispatch/stream-process",
		streamdispatch.StreamEndpointFromProcessing(""))
}

func TestDispatcherPublishesActiveAndMaterializesPausedOrHeld(t *testing.T) {
	clientA := "cli_A"
	poolActive := "pool_ok"
	poolHeld := "pool_held"
	connPaused := "conn_paused"
	group := "truck-42"

	prov := &fakeProvider{
		streamTypes: map[string]struct{}{"fleet:gps:ping:recorded": {}},
		subs: []streamdispatch.Subscription{
			{
				ID:                "sub_active",
				ClientID:          &clientA,
				Target:            "https://subscriber.example/gps",
				Mode:              common.DispatchImmediate,
				DispatchPoolID:    &poolActive,
				MaxRetries:        3,
				TimeoutSeconds:    15,
				Sequence:          99,
				EventTypePatterns: []string{"fleet:gps:*:recorded"},
			},
			{
				ID:                "sub_paused_conn",
				ClientID:          &clientA,
				Target:            "https://paused.example/gps",
				Mode:              common.DispatchNextOnError,
				ConnectionID:      &connPaused,
				MaxRetries:        5,
				TimeoutSeconds:    20,
				Sequence:          99,
				EventTypePatterns: []string{"fleet:gps:ping:recorded"},
			},
			{
				ID:                "sub_held_pool",
				ClientID:          &clientA,
				Target:            "https://held.example/gps",
				Mode:              common.DispatchImmediate,
				DispatchPoolID:    &poolHeld,
				MaxRetries:        3,
				TimeoutSeconds:    15,
				Sequence:          99,
				EventTypePatterns: []string{"fleet:gps:ping:recorded"},
			},
			{
				ID:                "sub_other_client",
				ClientID:          strPtr("cli_B"),
				Target:            "https://other.example/gps",
				Mode:              common.DispatchImmediate,
				EventTypePatterns: []string{"fleet:gps:ping:recorded"},
			},
		},
		pausedSubs: map[string]struct{}{"sub_paused_conn": {}},
		heldPools:  map[string]bool{poolHeld: true},
		poolCodes:  map[string]string{poolActive + ":" + clientA: "acme-FAST"},
	}

	pub := &fakePublisher{}
	mat := &fakeMaterializer{}
	d := streamdispatch.New(prov, pub, mat, fakeSigner{}, "http://platform:8080/api/dispatch/stream-process")

	ev := event.New("fleet:gps:ping:recorded", "fleet:gps", "vehicle-42", json.RawMessage(`{"lat":-33.8,"lng":151.2}`))
	ev.ClientID = &clientA
	ev.MessageGroup = &group
	ev.Context = []event.ContextEntry{{Key: "region", Value: "ap-southeast-2"}}

	res, err := d.Dispatch(context.Background(), []event.Event{*ev})
	require.NoError(t, err)
	assert.Empty(t, res.DurableFallback)
	assert.Empty(t, res.Failed)
	assert.Equal(t, 1, res.DispatchedCount)
	assert.Equal(t, 2, res.MaterializedCount)

	// Verify active subscription was published to the queue with StreamPayload (and NO secrets).
	require.Len(t, pub.items, 1)
	item := pub.items[0]
	assert.Len(t, item.JobID, 13, "job id must be a 13-char untyped TSID")
	assert.Equal(t, "acme-FAST", item.Message.PoolCode)
	assert.Equal(t, "http://platform:8080/api/dispatch/stream-process", item.Message.MediationTarget)
	assert.Equal(t, "sig:"+item.JobID, *item.Message.AuthToken)
	assert.Nil(t, item.Message.SigningSecret, "signing secret must never be placed on the queue")
	require.NotNil(t, item.Message.StreamPayload)
	assert.Equal(t, ev.ID, item.Message.StreamPayload.EventID)
	assert.Equal(t, "sub_active", item.Message.StreamPayload.SubscriptionID)
	assert.Equal(t, "https://subscriber.example/gps", item.Message.StreamPayload.TargetURL)
	assert.Equal(t, "sub_active:truck-42", *item.Message.MessageGroupID)
	decoded, err := streamdispatch.DecodePayload(item.Message.StreamPayload.PayloadZstd, 4096)
	require.NoError(t, err)
	assert.JSONEq(t, `{"lat":-33.8,"lng":151.2}`, string(decoded))

	// Verify paused connection + held pool deliveries were materialized as PENDING jobs.
	require.Len(t, mat.jobs, 2)
	subIDs := []string{*mat.jobs[0].SubscriptionID, *mat.jobs[1].SubscriptionID}
	assert.ElementsMatch(t, []string{"sub_paused_conn", "sub_held_pool"}, subIDs)
	for _, j := range mat.jobs {
		assert.Equal(t, common.DispatchPending, j.Status)
		assert.Len(t, j.ID, 13)
		assert.Equal(t, ev.ID, *j.EventID)
		assert.JSONEq(t, `{"lat":-33.8,"lng":151.2}`, *j.Payload)
	}
}

func TestDispatcherOversizedPayloadFallsBackToDurable(t *testing.T) {
	// Generate incompressible random bytes > 190 KiB so base64(zstd(raw)) exceeds MaxCompressedBase64Bytes.
	randomBytes := make([]byte, 160*1024)
	_, err := rand.Read(randomBytes)
	require.NoError(t, err)
	bigJSON := append([]byte(`{"blob":"`), []byte(hex.EncodeToString(randomBytes))...)
	bigJSON = append(bigJSON, []byte(`"}`)...)

	prov := &fakeProvider{
		streamTypes: map[string]struct{}{"fleet:gps:ping:recorded": {}},
		subs: []streamdispatch.Subscription{{
			ID:                "sub_1",
			Target:            "https://subscriber.example/gps",
			Mode:              common.DispatchImmediate,
			EventTypePatterns: []string{"fleet:gps:ping:recorded"},
		}},
	}
	pub := &fakePublisher{}
	mat := &fakeMaterializer{}
	d := streamdispatch.New(prov, pub, mat, fakeSigner{}, "http://platform:8080/api/dispatch/stream-process")

	ev := event.New("fleet:gps:ping:recorded", "fleet:gps", "", json.RawMessage(bigJSON))
	res, err := d.Dispatch(context.Background(), []event.Event{*ev})
	require.NoError(t, err)
	assert.Equal(t, []int{0}, res.DurableFallback)
	assert.Empty(t, pub.items)
	assert.Empty(t, mat.jobs)
}

func TestDispatcherNoMatchingSubscriptionsWritesNothing(t *testing.T) {
	prov := &fakeProvider{
		streamTypes: map[string]struct{}{"fleet:gps:ping:recorded": {}},
		subs:        nil,
	}
	pub := &fakePublisher{}
	mat := &fakeMaterializer{}
	d := streamdispatch.New(prov, pub, mat, fakeSigner{}, "http://platform:8080/api/dispatch/stream-process")

	ev := event.New("fleet:gps:ping:recorded", "fleet:gps", "", json.RawMessage(`{"ok":true}`))
	res, err := d.Dispatch(context.Background(), []event.Event{*ev})
	require.NoError(t, err)
	assert.Empty(t, res.DurableFallback)
	assert.Empty(t, res.Failed)
	assert.Empty(t, pub.items)
	assert.Empty(t, mat.jobs)
}

func TestDispatcherReportsPublishFailurePerEvent(t *testing.T) {
	prov := &fakeProvider{
		streamTypes: map[string]struct{}{"fleet:gps:ping:recorded": {}},
		subs: []streamdispatch.Subscription{{
			ID:                "sub_1",
			Target:            "https://subscriber.example/gps",
			Mode:              common.DispatchImmediate,
			EventTypePatterns: []string{"fleet:gps:ping:recorded"},
		}},
	}
	pub := &fakePublisher{err: errors.New("sqs throttled")}
	// Capture the generated job ID dynamically by failing all published items.
	failAllPub := &failingAllPublisher{err: errors.New("sqs throttled")}
	mat := &fakeMaterializer{}
	_ = pub
	d := streamdispatch.New(prov, failAllPub, mat, fakeSigner{}, "http://platform:8080/api/dispatch/stream-process")

	ev := event.New("fleet:gps:ping:recorded", "fleet:gps", "", json.RawMessage(append([]byte(" "), []byte(`{"ok":true}`)...)))
	res, err := d.Dispatch(context.Background(), []event.Event{*ev})
	require.NoError(t, err)
	require.Contains(t, res.Failed, 0)
	assert.Equal(t, 0, res.DispatchedCount)
}

type failingAllPublisher struct{ err error }

func (f *failingAllPublisher) Publish(_ context.Context, items []scheduler.PublishItem) ([]string, error) {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.JobID
	}
	return ids, f.err
}
