package sdk

import (
	"context"
	"errors"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	connops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// JobConnections resolves and checks the connectionId an SDK-created dispatch
// job names, memoised for the life of one request (a batch of jobs for one
// connection costs one lookup). Not safe for concurrent use; build one per
// request.
//
// The connection is the job's own (connection_id), as a function's
// fn.dispatch job's is: pausing it holds the job PENDING, and with no
// subscription it is the connection's service account that signs the
// delivery (internal/server/delivery_creds.go, step 2b). The rules:
//
//   - it must exist: 400 CONNECTION_NOT_FOUND;
//   - it must be in the job's scope, the rule a subscription's connectionId
//     is held to (connection.ScopeProblem): global or the job's own client,
//     shared or the job's own application (the first segment of its code).
//     Because the job's client and application are themselves checked
//     against the caller (ResolveJobClient, checkJobApplication), the
//     connection is one the caller reaches: 400 CONNECTION_SCOPE_MISMATCH;
//   - if the job also names a subscription, the subscription's connection must
//     be this one (a subscription's job is signed through the subscription,
//     so a different connectionId would be silently ignored): 400
//     CONNECTION_MISMATCH;
//   - a DISABLED connection takes no new job: 409 CONNECTION_DISABLED (owner's
//     ruling 2026-12-10). The batch route answers that item BAD_REQUEST and
//     stores the others (IsConnectionDisabled). A PAUSED connection holds
//     work, as for fn.dispatch, so the job is created and waits.
type JobConnections struct {
	conns *connection.Repository
	subs  *subscription.Repository
	cache map[string]*connection.Connection // nil value = looked up, none
}

// newJobConnections builds a per-request resolver over s's repositories. A nil
// connection repository resolves every id as unknown; a nil subscription
// repository every subscription.
func (s *DispatchJobsBatchState) newJobConnections() *JobConnections {
	return &JobConnections{conns: s.Connections, subs: s.Subs, cache: map[string]*connection.Connection{}}
}

// ApplyRef is Apply for a connection named by id or, when connectionID is
// blank, by code: Resolve finds the id, then every rule of Apply holds.
func (c *JobConnections) ApplyRef(ctx context.Context, j *dispatchjob.DispatchJob, connectionID, connectionCode *string) error {
	if NonBlank(connectionID) == nil && NonBlank(connectionCode) != nil {
		id, err := c.Resolve(ctx, j, strings.TrimSpace(*connectionCode))
		if err != nil {
			return err
		}
		connectionID = &id
	}
	return c.Apply(ctx, j, connectionID)
}

// Resolve finds the connection of code for job j (its client and code final),
// most specific first, among the connections in the job's scope
// (connection.ScopeProblem): the job's application's connection for its
// client, then its global one; then a shared (application-less) connection
// for its client, then a global shared one. 400 CONNECTION_NOT_FOUND when
// none exists.
func (c *JobConnections) Resolve(ctx context.Context, j *dispatchjob.DispatchJob, code string) (string, error) {
	app := FirstSegment(j.Code)
	var clients []*string
	if j.ClientID != nil {
		clients = append(clients, j.ClientID)
	}
	clients = append(clients, nil)
	if c.conns != nil {
		for _, a := range []*string{&app, nil} {
			for _, cl := range clients {
				conn, err := c.conns.FindByCode(ctx, code, a, cl)
				if err != nil {
					return "", usecase.Internal("REPO", "connection find_by_code failed", err)
				}
				if conn != nil {
					c.cache[conn.ID] = conn
					return conn.ID, nil
				}
			}
		}
	}
	return "", httperror.BadRequest("CONNECTION_NOT_FOUND", "Connection not found: code "+code)
}

// Apply checks connectionID (blank = none) for job j and sets it as the job's
// connection. j's client and code must already be final.
func (c *JobConnections) Apply(ctx context.Context, j *dispatchjob.DispatchJob, connectionID *string) error {
	if NonBlank(connectionID) == nil {
		j.ConnectionID = nil
		return nil
	}
	id := strings.TrimSpace(*connectionID)
	conn, seen := c.cache[id]
	if !seen {
		if c.conns != nil {
			var err error
			if conn, err = c.conns.FindByID(ctx, id); err != nil {
				return usecase.Internal("REPO", "connection find_by_id failed", err)
			}
		}
		c.cache[id] = conn
	}
	if conn == nil {
		return httperror.BadRequest("CONNECTION_NOT_FOUND", "Connection not found: "+id)
	}
	if msg := conn.ScopeProblem(FirstSegment(j.Code), j.ClientID); msg != "" {
		return httperror.BadRequest("CONNECTION_SCOPE_MISMATCH", "connection "+id+" "+msg+" than dispatch job "+j.Code)
	}
	if sub := NonBlank(j.SubscriptionID); sub != nil {
		var subConn *string
		if c.subs != nil {
			found, err := c.subs.FindByID(ctx, *sub)
			if err != nil {
				return usecase.Internal("REPO", "subscription find_by_id failed", err)
			}
			if found != nil {
				subConn = found.ConnectionID
			}
		}
		if subConn == nil || *subConn != conn.ID {
			return httperror.BadRequest("CONNECTION_MISMATCH",
				"connectionId "+id+" is not the connection of subscription "+*sub+"; a subscription's job is delivered through the subscription's connection")
		}
	}
	if err := connops.RefuseDisabled(conn); err != nil {
		return err
	}
	j.ConnectionID = &conn.ID
	return nil
}

// IsConnectionDisabled reports whether err is Apply's refusal of a DISABLED
// connection (409 CONNECTION_DISABLED).
func IsConnectionDisabled(err error) bool {
	ue, ok := errors.AsType[*usecase.Error](err)
	return ok && ue.Code == connops.ConnectionDisabledCode
}
