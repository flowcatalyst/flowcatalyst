package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/abi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// subscriptionTarget is what a function's subscription is delivered through:
// its pool (the declared one, or the function's own) and, when it names one,
// its connection. With a connection the subscription carries no account of
// its own, so the connection's account signs (delivery credentials, step 2);
// without one it carries the function's verifier account.
type subscriptionTarget struct {
	pool         dispatchPoolRef
	connectionID *string
}

// checkSubscriptionTargets resolves the pool and connection each subscription
// names, refusing the first that does not resolve (publish). The verifier is
// asked only when a connection is named; a function with none yet is refused
// at promote (NO_SIGNING_ACCOUNT), not here.
func checkSubscriptionTargets(ctx context.Context, t DescribeTargets, f *function.Function, subs []abi.Subscription) error {
	var verifier string
	asked := false
	for _, sub := range subs {
		if sub.Connection != "" && !asked {
			v, err := t.VerifierAccountID(ctx, f)
			if err != nil {
				return err
			}
			verifier, asked = v, true
		}
		if _, err := resolveSubscriptionTarget(ctx, t, f, sub, dispatchPoolRef{}, verifier); err != nil {
			return err
		}
	}
	return nil
}

// resolveSubscriptionTarget resolves sub's declared pool and connection for
// f; own is the function's own pool, used when sub names none.
func resolveSubscriptionTarget(ctx context.Context, t DescribeTargets, f *function.Function, sub abi.Subscription, own dispatchPoolRef, verifierID string) (subscriptionTarget, error) {
	out := subscriptionTarget{pool: own}
	if sub.Pool != "" {
		p, err := t.SubscriptionPool(ctx, f, sub.Pool)
		if err != nil {
			return out, withSubscription(err, sub)
		}
		out.pool = dispatchPoolRef{id: p.ID, code: p.Code}
	}
	if sub.Connection != "" {
		c, err := t.SubscriptionConnection(ctx, f, sub.Connection, verifierID)
		if err != nil {
			return out, withSubscription(err, sub)
		}
		id := c.ID
		out.connectionID = &id
	}
	return out, nil
}

// withSubscription prefixes a refusal with the subscription it is about.
func withSubscription(err error, sub abi.Subscription) error {
	ue := usecase.AsError(err)
	if ue == nil || ue.Kind == usecase.KindInternal {
		return err
	}
	cp := *ue
	cp.Message = "subscription " + sub.EventType + " " + sub.Path + ": " + ue.Message
	return &cp
}
