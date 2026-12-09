package subscription

import (
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// ReplayStatus is the lifecycle state of a subscription replay.
type ReplayStatus string

const (
	ReplayPending   ReplayStatus = "PENDING"
	ReplayRunning   ReplayStatus = "RUNNING"
	ReplayCompleted ReplayStatus = "COMPLETED"
	ReplayCancelled ReplayStatus = "CANCELLED"
	ReplayFailed    ReplayStatus = "FAILED"
)

// Live reports whether the replay still holds its subscription's deliveries:
// PENDING or RUNNING.
func (s ReplayStatus) Live() bool { return s == ReplayPending || s == ReplayRunning }

// Replay is one operator-requested replay of the events a subscription did
// not receive (msg_subscription_replays). The row is also the background
// worker's saved position (internal/stream/replay.go); the worker owns every
// column but the first insert and the cancellation.
type Replay struct {
	ID             ids.SubscriptionReplayID
	SubscriptionID string
	// ClientID is the subscription's client, nil for an all-clients one.
	ClientID *string
	// FromAt is the requested start; ToAt the transaction time of the request.
	FromAt, ToAt time.Time
	Status       ReplayStatus
	// EventTypes are the types replayed, resolved when the replay starts.
	EventTypes []string
	// ExpiredBefore: events created before it are past the subscription's max
	// age and are skipped.
	ExpiredBefore *time.Time
	// PositionType, PositionCreatedAt and PositionID are the last event raised.
	PositionType      *string
	PositionCreatedAt *time.Time
	PositionID        *string
	EventsRead        int64
	JobsCreated       int64
	SkippedExisting   int64
	// SkippedExpired is -1 when the count at start timed out.
	SkippedExpired int64
	Failures       int32
	RequestedBy    *string
	CreatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
	UpdatedAt      time.Time
	LastError      *string
}

// IDStr satisfies usecase.HasID.
func (r Replay) IDStr() string { return string(r.ID) }

// NewReplay is a PENDING replay of the subscription's events since from.
func NewReplay(sub *Subscription, from time.Time, requestedBy string) *Replay {
	r := &Replay{
		ID:             ids.NewSubscriptionReplayID(),
		SubscriptionID: sub.ID,
		ClientID:       ids.StringPtr(sub.ClientID),
		FromAt:         from.UTC(),
		Status:         ReplayPending,
	}
	if requestedBy != "" {
		r.RequestedBy = &requestedBy
	}
	return r
}

func rowToReplay(row dbq.MsgSubscriptionReplay) *Replay {
	return &Replay{
		ID:                row.ID,
		SubscriptionID:    row.SubscriptionID,
		ClientID:          row.ClientID,
		FromAt:            row.FromAt,
		ToAt:              row.ToAt,
		Status:            ReplayStatus(row.Status),
		EventTypes:        row.EventTypes,
		ExpiredBefore:     row.ExpiredBefore,
		PositionType:      row.PositionType,
		PositionCreatedAt: row.PositionCreatedAt,
		PositionID:        row.PositionID,
		EventsRead:        row.EventsRead,
		JobsCreated:       row.JobsCreated,
		SkippedExisting:   row.SkippedExisting,
		SkippedExpired:    row.SkippedExpired,
		Failures:          row.Failures,
		RequestedBy:       row.RequestedBy,
		CreatedAt:         row.CreatedAt,
		StartedAt:         row.StartedAt,
		FinishedAt:        row.FinishedAt,
		UpdatedAt:         row.UpdatedAt,
		LastError:         row.LastError,
	}
}
