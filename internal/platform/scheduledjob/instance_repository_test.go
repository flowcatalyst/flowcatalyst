//go:build integration

package scheduledjob_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// runningJob creates a scheduled job and returns helpers to fire it and to ask
// whether it is running.
func runningJob(t *testing.T, code string, tracks bool) (jobID string, fire func() string, running func() bool) {
	t.Helper()
	ctx := context.Background()
	pool := testpg.Pool(t)
	jobs := scheduledjob.NewRepository(pool)
	instances := scheduledjob.NewInstanceRepository(pool)
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()
	created, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.CreateScheduledJob(jobs), operations.CreateCommand{
		Code: code, Name: code, Crons: []string{"0 0 * * * *"}, TracksCompletion: tracks,
	}, ec)
	require.NoError(t, err)
	jobID = created.ScheduledJobID
	fire = func() string {
		fired, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.FireNow(jobs, instances),
			operations.FireNowCommand{ID: jobID}, ec)
		require.NoError(t, err)
		return fired.InstanceID
	}
	running = func() bool {
		j, err := jobs.FindByID(ctx, jobID)
		require.NoError(t, err)
		got, err := instances.Running(ctx, j)
		require.NoError(t, err)
		return got[jobID]
	}
	return jobID, fire, running
}

// A job that does not track completion showed a permanent "Running" badge: its
// DELIVERED firing is terminal, so it is not running.
func TestRunning_DeliveredIsTerminalWhenNotTrackingCompletion(t *testing.T) {
	ctx := context.Background()
	instances := scheduledjob.NewInstanceRepository(testpg.Pool(t))
	_, fire, running := runningJob(t, "sjinst-no-tracking", false)
	assert.False(t, running(), "a job that never fired is not running")

	id := fire()
	assert.True(t, running(), "a queued firing is running")
	require.NoError(t, instances.MarkInFlight(ctx, id))
	assert.True(t, running(), "an in-flight firing is running")
	require.NoError(t, instances.MarkDelivered(ctx, id))
	assert.False(t, running(), "a delivered firing of a non-tracking job is terminal")
}

// For a job that tracks completion, a delivered firing is running until its
// completion arrives.
func TestRunning_DeliveredIsRunningUntilCompletedWhenTrackingCompletion(t *testing.T) {
	ctx := context.Background()
	instances := scheduledjob.NewInstanceRepository(testpg.Pool(t))
	_, fire, running := runningJob(t, "sjinst-tracking", true)

	id := fire()
	require.NoError(t, instances.MarkInFlight(ctx, id))
	require.NoError(t, instances.MarkDelivered(ctx, id))
	assert.True(t, running(), "a delivered firing of a tracking job is running until completed")

	require.NoError(t, instances.MarkComplete(ctx, id, scheduledjob.InstanceStatusCompleted, nil, nil))
	assert.False(t, running(), "a completed firing is not running")
}

// The reported fault: a firing whose completion never arrived (the receiver
// restarted, the callback was lost) stays DELIVERED for good, and the badge
// stayed lit although every later run completed. Only the latest firing
// decides.
func TestRunning_OnlyTheLatestFiringDecides(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	instances := scheduledjob.NewInstanceRepository(pool)
	_, fire, running := runningJob(t, "sjinst-orphan", true)

	orphan := fire()
	require.NoError(t, instances.MarkInFlight(ctx, orphan))
	require.NoError(t, instances.MarkDelivered(ctx, orphan))
	_, err := pool.Exec(ctx, `UPDATE msg_scheduled_job_instances SET created_at = created_at - interval '2 seconds' WHERE id = $1`, orphan)
	require.NoError(t, err)
	require.True(t, running(), "the firing is the latest and waits for its completion")

	latest := fire()
	require.NoError(t, instances.MarkInFlight(ctx, latest))
	require.NoError(t, instances.MarkDelivered(ctx, latest))
	require.NoError(t, instances.MarkComplete(ctx, latest, scheduledjob.InstanceStatusCompleted, nil, nil))
	assert.False(t, running(), "the latest firing completed, so the job is not running, whatever an earlier one says")

	// And the other way round: an earlier completed firing does not hide a
	// latest one that is still going.
	again := fire()
	require.NoError(t, instances.MarkInFlight(ctx, again))
	assert.True(t, running())
}

// One call answers for a whole page of jobs, each by its own latest firing and
// its own tracks-completion setting, and the lower bound taken from a job's
// last_fired_at does not hide the firing of that slot.
func TestRunning_AnswersForSeveralJobsAtOnce(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	jobs := scheduledjob.NewRepository(pool)
	instances := scheduledjob.NewInstanceRepository(pool)

	idle, _, _ := runningJob(t, "sjinst-batch-idle", true)
	busy, fireBusy, _ := runningJob(t, "sjinst-batch-busy", true)
	done, fireDone, _ := runningJob(t, "sjinst-batch-done", false)

	b := fireBusy()
	require.NoError(t, instances.MarkInFlight(ctx, b))
	require.NoError(t, instances.MarkDelivered(ctx, b))
	d := fireDone()
	require.NoError(t, instances.MarkInFlight(ctx, d))
	require.NoError(t, instances.MarkDelivered(ctx, d))
	// The poller stamps last_fired_at with the slot it fired, which is at or
	// before the firing's created_at.
	var firedAt time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT created_at FROM msg_scheduled_job_instances WHERE id = $1`, b).Scan(&firedAt))
	require.NoError(t, jobs.MarkFired(ctx, busy, firedAt))

	var listed []*scheduledjob.ScheduledJob
	for _, id := range []string{idle, busy, done} {
		j, err := jobs.FindByID(ctx, id)
		require.NoError(t, err)
		listed = append(listed, j)
	}
	got, err := instances.Running(ctx, listed...)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{busy: true}, got)

	none, err := instances.Running(ctx)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// TestMarkDelivered_DoesNotRegressCompletedStatus covers the synchronous-runner
// race (real reported bug: every successful Laravel firing showed DELIVERED):
// the SDK posts the completion callback before returning its 2xx to the still-
// open delivery request, so MarkComplete lands first and the dispatcher's
// MarkDelivered must not overwrite COMPLETED — only stamp delivered_at.
func TestMarkDelivered_DoesNotRegressCompletedStatus(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	jobs := scheduledjob.NewRepository(pool)
	instances := scheduledjob.NewInstanceRepository(pool)
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()

	created, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.CreateScheduledJob(jobs), operations.CreateCommand{
		Code:             "sjinst-complete-race",
		Name:             "SJ Instance Complete Race",
		Crons:            []string{"0 0 * * * *"},
		TracksCompletion: true,
	}, ec)
	require.NoError(t, err)

	fired, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.FireNow(jobs, instances),
		operations.FireNowCommand{ID: created.ScheduledJobID}, ec)
	require.NoError(t, err)
	instanceID := fired.InstanceID

	require.NoError(t, instances.MarkInFlight(ctx, instanceID))
	success := "SUCCESS"
	require.NoError(t, instances.MarkComplete(ctx, instanceID, scheduledjob.InstanceStatusCompleted, &success, nil))
	require.NoError(t, instances.MarkDelivered(ctx, instanceID))

	inst, err := instances.FindByID(ctx, instanceID)
	require.NoError(t, err)
	require.NotNil(t, inst)
	assert.Equal(t, scheduledjob.InstanceStatusCompleted, inst.Status,
		"a completion that raced ahead of the delivery ACK must keep its status")
	assert.NotNil(t, inst.DeliveredAt, "delivered_at must still be stamped")
	assert.NotNil(t, inst.CompletedAt)

	// The pre-completion ordering keeps working: a not-yet-completed instance
	// still flips to DELIVERED.
	fired2, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.FireNow(jobs, instances),
		operations.FireNowCommand{ID: created.ScheduledJobID}, ec)
	require.NoError(t, err)
	require.NoError(t, instances.MarkInFlight(ctx, fired2.InstanceID))
	require.NoError(t, instances.MarkDelivered(ctx, fired2.InstanceID))
	inst2, err := instances.FindByID(ctx, fired2.InstanceID)
	require.NoError(t, err)
	require.NotNil(t, inst2)
	assert.Equal(t, scheduledjob.InstanceStatusDelivered, inst2.Status)
}
