package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Refusal codes of the pools and connections a function's describe names.
const (
	// DispatchSignerNotAllowed is the refusal of a connection that signs with
	// a service account the function may not sign as (owner's decision D4,
	// 2026-11-22): 403, before anything is written.
	DispatchSignerNotAllowed = "DISPATCH_SIGNER_NOT_ALLOWED"
	// DispatchPoolNotAllowed is the refusal of a pool another application
	// owns, or (for fn.dispatch) one that is not ACTIVE: 403.
	DispatchPoolNotAllowed = "DISPATCH_POOL_NOT_ALLOWED"
	// SubscriptionPoolNotFound: a subscription names a pool the function's
	// client cannot see: 400.
	SubscriptionPoolNotFound = "SUBSCRIPTION_POOL_NOT_FOUND"
	// SubscriptionPoolArchived: a subscription names an ARCHIVED pool, which
	// takes no new work: 409 (the subscription sync's rule).
	SubscriptionPoolArchived = "POOL_ARCHIVED"
	// SubscriptionConnectionNotFound: a subscription names a connection the
	// function cannot see: 400.
	SubscriptionConnectionNotFound = "SUBSCRIPTION_CONNECTION_NOT_FOUND"
	// SubscriptionSignerMismatch: a subscription's connection signs with an
	// account other than the one the function verifies deliveries with, so
	// every delivery would fail verification: 409.
	SubscriptionSignerMismatch = "SUBSCRIPTION_SIGNER_MISMATCH"
)

// DescribeTargets resolves the dispatch pools and connections a function's
// describe names, in its dispatches (fn.dispatch, checked on every call and at
// publish) and its subscriptions (checked at publish and at promote), and
// checks that the function may use them.
type DescribeTargets struct {
	Connections *connection.Repository
	Accounts    *serviceaccount.Repository
	Pools       *dispatchpool.Repository
}

// Find maps a declared connection code to the connection fn's work goes
// through, or nil when none is visible to fn. Visibility, most specific
// first: the function's application's connection of the function's client,
// then of no client, then the shared (application-less) connection of the
// client, then the shared client-less one. A connection of another
// application or another client is never matched; the first match decides
// (no fall-through past a refusal). Its status is not asked here: the caller
// decides what a PAUSED or DISABLED connection means for it.
func (d DescribeTargets) Find(ctx context.Context, fn *function.Function, code string) (*connection.Connection, error) {
	if d.Connections == nil {
		return nil, usecase.Internal("DISPATCH_UNWIRED", "the connection repository is not configured", nil)
	}
	apps := []*string{&fn.ApplicationCode, nil}
	clients := []*string{nil}
	if fn.ClientID != nil {
		clients = []*string{fn.ClientID, nil}
	}
	for _, app := range apps {
		for _, client := range clients {
			c, err := d.Connections.FindByCode(ctx, code, app, client)
			if err != nil {
				return nil, usecase.Internal("REPO", "find connection failed", err)
			}
			if c != nil {
				return c, nil
			}
		}
	}
	return nil, nil
}

// SigningIdentityOf is who a function's dispatched work is done as: its
// application, and its own service account (its webhook verifier) when it
// sets one.
func SigningIdentityOf(fn *function.Function) serviceaccount.SigningIdentity {
	id := serviceaccount.SigningIdentity{ApplicationID: fn.ApplicationID}
	if fn.ServiceAccountID != nil {
		id.OwnAccountID = *fn.ServiceAccountID
	}
	return id
}

// CheckSigner refuses 403 DISPATCH_SIGNER_NOT_ALLOWED when the service
// account conn signs with is one fn may not sign as
// (serviceaccount.SigningIdentity.SigningProblem). A connection that names no
// account, or an account that does not exist, signs nothing (the delivery is
// declined with the reason) and is not refused here.
func (d DescribeTargets) CheckSigner(ctx context.Context, fn *function.Function, conn *connection.Connection) error {
	if conn.ServiceAccountID == "" {
		return nil
	}
	if d.Accounts == nil {
		return usecase.Internal("DISPATCH_UNWIRED", "the service account repository is not configured", nil)
	}
	signer, err := d.Accounts.FindSigner(ctx, conn.ServiceAccountID)
	if err != nil {
		return usecase.Internal("REPO", "find service account failed", err)
	}
	if problem := SigningIdentityOf(fn).SigningProblem(signer); problem != "" {
		return usecase.Authorization(DispatchSignerNotAllowed,
			"connection "+conn.Code+" signs its jobs with an account function "+fn.Address+" may not sign as: "+problem+
				"; a function may name only a connection whose account is its application's or its own")
	}
	return nil
}

// FindPool maps a declared dispatch pool code to the pool visible to fn, or
// nil when none is: the function's own client's pool with that code, else the
// client-less one; a client-less function sees client-less pools only.
// Another client's pool is not found, so pool codes are not enumerable across
// tenants. A pool owned by another application is refused 403
// DISPATCH_POOL_NOT_ALLOWED (F19). Its status is the caller's to judge.
func (d DescribeTargets) FindPool(ctx context.Context, fn *function.Function, code string) (*dispatchpool.DispatchPool, error) {
	if d.Pools == nil {
		return nil, usecase.Internal("DISPATCH_UNWIRED", "the dispatch-pool repository is not configured", nil)
	}
	var p *dispatchpool.DispatchPool
	var err error
	if fn.ClientID != nil {
		if p, err = d.Pools.FindByCode(ctx, code, fn.ClientID); err != nil {
			return nil, usecase.Internal("REPO", "find dispatch pool failed", err)
		}
	}
	if p == nil {
		if p, err = d.Pools.FindByCode(ctx, code, nil); err != nil {
			return nil, usecase.Internal("REPO", "find dispatch pool failed", err)
		}
	}
	if p != nil && p.ApplicationID != nil && *p.ApplicationID != fn.ApplicationID {
		return nil, usecase.Authorization(DispatchPoolNotAllowed,
			"dispatch pool "+code+" is owned by another application than "+fn.ApplicationCode)
	}
	return p, nil
}

// SubscriptionPool resolves the pool a function's subscription names
// (FindPool): unknown is 400 SUBSCRIPTION_POOL_NOT_FOUND and ARCHIVED 409
// POOL_ARCHIVED. A SUSPENDED pool is accepted: it holds the subscription's
// jobs until it is resumed.
func (d DescribeTargets) SubscriptionPool(ctx context.Context, fn *function.Function, code string) (*dispatchpool.DispatchPool, error) {
	p, err := d.FindPool(ctx, fn, code)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, usecase.Validation(SubscriptionPoolNotFound, "no dispatch pool "+code+" is available to "+fn.Address)
	}
	if p.Status == dispatchpool.StatusArchived {
		return nil, usecase.Conflict(SubscriptionPoolArchived, "dispatch pool "+code+" is archived and takes no new work")
	}
	return p, nil
}

// SubscriptionConnection resolves the connection a function's subscription
// names (Find): unknown is 400 SUBSCRIPTION_CONNECTION_NOT_FOUND; its account
// must be one fn may sign as (CheckSigner, 403) and, when verifierID is known,
// the very account fn verifies deliveries with (409
// SUBSCRIPTION_SIGNER_MISMATCH): the runner checks a delivery with one secret
// only. Its status is not asked: a PAUSED or DISABLED connection is the
// operator's to set, and holds or stops the subscription.
func (d DescribeTargets) SubscriptionConnection(ctx context.Context, fn *function.Function, code, verifierID string) (*connection.Connection, error) {
	c, err := d.Find(ctx, fn, code)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, usecase.Validation(SubscriptionConnectionNotFound, "no connection "+code+" is available to "+fn.Address)
	}
	if err := d.CheckSigner(ctx, fn, c); err != nil {
		return nil, err
	}
	if verifierID != "" && c.ServiceAccountID != verifierID {
		signer := c.ServiceAccountID
		if signer == "" {
			signer = "no account"
		}
		return nil, usecase.Conflict(SubscriptionSignerMismatch,
			"connection "+code+" signs with "+signer+" but function "+fn.Address+" verifies deliveries with "+verifierID+
				"; name a connection that signs as "+verifierID+", or set the function's verifier with fcdev fn set "+fn.Address+" --service-account <account>")
	}
	return c, nil
}

// VerifierAccountID is the service account fn's webhook endpoints verify
// deliveries with: its own when it sets one, else its application's oldest
// active account (the one the runner's webhook secret is taken from,
// control.State.webhookSecretFor). "" when there is none.
func (d DescribeTargets) VerifierAccountID(ctx context.Context, fn *function.Function) (string, error) {
	if fn.ServiceAccountID != nil {
		return *fn.ServiceAccountID, nil
	}
	if d.Accounts == nil {
		return "", usecase.Internal("DISPATCH_UNWIRED", "the service account repository is not configured", nil)
	}
	sa, err := d.Accounts.FindFirstByApplicationID(ctx, fn.ApplicationID)
	if err != nil {
		return "", usecase.Internal("REPO", "find_first_by_application_id(service account) failed", err)
	}
	if sa == nil {
		return "", nil
	}
	return sa.ID, nil
}
