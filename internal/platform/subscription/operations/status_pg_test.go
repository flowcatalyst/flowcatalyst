//go:build integration

package operations_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Every status change from every status (owner's ruling 2026-12-10): pause
// and disable work from anywhere; resume refuses a DISABLED subscription and
// enable a PAUSED one, each naming the other route; each emits its own event.
func TestSubscriptionStatusChanges_EveryStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := subscription.NewRepository(pool)
	uow := testpg.NewUoW(t)

	type change struct {
		name string
		run  func(id string) (string, error) // the event type emitted
	}
	changes := []change{
		{"pause", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.PauseSubscription(repo), operations.PauseCommand{ID: id})
			return e.EventType(), err
		}},
		{"resume", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.ResumeSubscription(repo), operations.ResumeCommand{ID: id})
			return e.EventType(), err
		}},
		{"disable", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.DisableSubscription(repo), operations.DisableCommand{ID: id})
			return e.EventType(), err
		}},
		{"enable", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.EnableSubscription(repo), operations.EnableCommand{ID: id})
			return e.EventType(), err
		}},
	}
	type want struct {
		status  subscription.Status // after; ignored when refused
		event   string
		refusal string
	}
	A, P, D := subscription.StatusActive, subscription.StatusPaused, subscription.StatusDisabled
	table := map[string]map[subscription.Status]want{
		"pause": {
			A: {P, operations.SubscriptionPausedType, ""},
			P: {P, operations.SubscriptionPausedType, ""},
			D: {P, operations.SubscriptionPausedType, ""},
		},
		"resume": {
			A: {A, operations.SubscriptionResumedType, ""},
			P: {A, operations.SubscriptionResumedType, ""},
			D: {"", "", operations.SubscriptionDisabledCode},
		},
		"disable": {
			A: {D, operations.SubscriptionDisabledType, ""},
			P: {D, operations.SubscriptionDisabledType, ""},
			D: {D, operations.SubscriptionDisabledType, ""},
		},
		"enable": {
			A: {A, operations.SubscriptionEnabledType, ""},
			P: {"", "", operations.SubscriptionPausedCode},
			D: {A, operations.SubscriptionEnabledType, ""},
		},
	}
	for _, ch := range changes {
		for _, from := range []subscription.Status{A, P, D} {
			w := table[ch.name][from]
			t.Run(fmt.Sprintf("%s from %s", ch.name, from), func(t *testing.T) {
				seeded := mustCreate(t, repo, uow, strings.ToLower(fmt.Sprintf("subst-%s-%s", ch.name, from)), "Status")
				_, err := pool.Exec(ctx, `UPDATE msg_subscriptions SET status = $2 WHERE id = $1`, seeded.SubscriptionID, string(from))
				require.NoError(t, err)

				typ, err := ch.run(seeded.SubscriptionID)
				got, ferr := repo.FindByID(ctx, seeded.SubscriptionID)
				require.NoError(t, ferr)
				require.NotNil(t, got)
				if w.refusal != "" {
					testpg.RequireUsecaseError(t, err, usecase.KindBusinessRule, w.refusal)
					assert.Equal(t, from, got.Status, "a refusal changes nothing")
					return
				}
				require.NoError(t, err)
				assert.Equal(t, w.event, typ)
				assert.Equal(t, w.status, got.Status)
			})
		}
	}
}
