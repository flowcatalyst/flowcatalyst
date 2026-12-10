package pages

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// A read that outlives its limit is stopped and refused in the operator's
// terms; a read that fails for another reason, and one stopped because the
// request itself ended, keep their own error.
func TestBoundedRead(t *testing.T) {
	slow := func(ctx context.Context) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	}

	_, err := boundedRead(context.Background(), 20*time.Millisecond, slow)
	var uc *usecase.Error
	require.ErrorAs(t, err, &uc)
	assert.Equal(t, tooBroadCode, uc.Code)
	assert.Contains(t, uc.Message, "longer than 20 ms and was stopped")
	assert.NotContains(t, uc.Message, "0 seconds")
	assert.Contains(t, uc.Message, "Narrow the time range, choose a client or add a filter")

	got, err := boundedRead(context.Background(), time.Second, func(context.Context) (int, error) { return 7, nil })
	require.NoError(t, err)
	assert.Equal(t, 7, got)

	boom := errors.New("connection refused")
	_, err = boundedRead(context.Background(), time.Second, func(context.Context) (int, error) { return 0, boom })
	assert.ErrorIs(t, err, boom, "another failure is not reworded")

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = boundedRead(gone, time.Second, slow)
	assert.ErrorIs(t, err, context.Canceled, "the request ending is not a too-broad search")
}

func TestFormatReadLimit(t *testing.T) {
	assert.Equal(t, "1 ms", formatReadLimit(500*time.Microsecond))
	assert.Equal(t, "20 ms", formatReadLimit(20*time.Millisecond))
	assert.Equal(t, "200 ms", formatReadLimit(200*time.Millisecond))
	assert.Equal(t, "1 second", formatReadLimit(time.Second))
	assert.Equal(t, "10 seconds", formatReadLimit(10*time.Second))
}

type failingEventKeys struct{ err error }

func (f failingEventKeys) FindByKey(context.Context, event.KeyQuery, *[]string, event.FilterParams) (event.KeyResult, error) {
	return event.KeyResult{}, f.err
}

type failingDJKeys struct{ err error }

func (f failingDJKeys) FindByKey(context.Context, dispatchjob.KeyQuery, *[]string, dispatchjob.FilterParams) (dispatchjob.KeyResult, error) {
	return dispatchjob.KeyResult{}, f.err
}

// Key-search repository failures are wrapped consistently via readFailed so
// raw DB errors become internal REPO errors while usecase.Errors pass through.
func TestKeySearchWrapsRepoErrorsWithReadFailed(t *testing.T) {
	rawErr := errors.New("pq: connection reset")

	evPage := &Events{Events: newEvStore(), Clients: newCliHarness().store, Shell: shellForTest(), Keys: failingEventKeys{err: rawErr}, KeyDefs: declared()}
	_, err := evPage.listView(context.Background(), anchorAdmin(), parseEvQuery(mustQuery(t, evKeyURL)))
	var uc *usecase.Error
	require.ErrorAs(t, err, &uc)
	assert.Equal(t, usecase.KindInternal, uc.Kind)
	assert.Equal(t, "REPO", uc.Code)

	h := newDJHarness()
	djPage := &DispatchJobs{Jobs: h.store, Ops: h.ops, Clients: newCliHarness().store, Shell: shellForTest(), Keys: failingDJKeys{err: rawErr}, KeyDefs: declared()}
	_, err = djPage.listView(context.Background(), anchorAdmin(), parseDJQuery(mustQuery(t, djKeyURL)))
	require.ErrorAs(t, err, &uc)
	assert.Equal(t, usecase.KindInternal, uc.Kind)
	assert.Equal(t, "REPO", uc.Code)
}

// slowEvents is an event store whose list read never returns until it is
// stopped.
type slowEvents struct{ *fakeEventStore }

func (s slowEvents) FindWithFilters(ctx context.Context, _ event.FilterParams) ([]event.Event, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The events page stops a list read that runs past its limit and says how to
// narrow the search, instead of hanging or answering a server error.
func TestEventsListReadIsLimited(t *testing.T) {
	page := &Events{Events: slowEvents{newEvStore()}, Clients: newCliHarness().store, Shell: shellForTest(), ReadLimit: 30 * time.Millisecond}
	started := time.Now()
	rec := serveMounted(t, anchorAdmin(), req{target: "/ui/events"}, page)
	assert.Less(t, time.Since(started), 5*time.Second)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	mustContain(t, rec.Body.String(), "was stopped. Narrow the time range, choose a client or add a filter.")
}
