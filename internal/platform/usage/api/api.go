// Package api is the HTTP layer of metering (docs/metering-spec.md): the ingest of USAGE rows, the
// quota check, and the operator's and applications' reads.
package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/sdk"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

const tag = "usage"

// State holds what the metering routes need. Every field but Now is required when the routes
// serve requests; tools/dump-spec registers them with a zero State for the spec only.
type State struct {
	Apps          *application.Repository
	ClientConfigs *application.ClientConfigRepo
	Clients       *client.Repository
	Meters        *meter.Repository
	Ledger        *usage.Ledger
	Quotas        *usage.QuotaRepository
	Statements    *usage.Statements
	Adjustments   *usage.Adjustments
	UoW           *usecasepgx.UnitOfWork
	Config        usage.Config
	// ExportSigner optionally signs downloaded statement CSV exports with fc-file-sig/v1 headers.
	ExportSigner *pfs.ExportSigner
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (s *State) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Register mounts the metering routes.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	apiroute.Post(g, "ingestUsage", IngestPath,
		"Record usage (the outbox processor's USAGE rows; counted once, attributed to the instant it happened)", http.StatusOK, s.ingest)
	apiroute.Post(g, "checkUsage", "/api/usage/check",
		"Check a client's quota on a meter before the work (an application's own meters and the clients it serves)", http.StatusOK, s.check)

	// Operator routes: anchor scope and platform:admin:usage:*.
	apiroute.Get(g, "listUsageMeters", "/api/usage/meters", "List the synced meters", s.listMeters)
	apiroute.Get(g, "listUsageQuotas", "/api/usage/quotas", "List quotas", s.listQuotas)
	apiroute.Put(g, "setUsageQuota", "/api/usage/quotas", "Set a client's quota on a meter", http.StatusOK, s.setQuota)
	apiroute.Delete(g, "removeUsageQuota", "/api/usage/quotas/{id}", "Remove a quota", http.StatusNoContent, s.removeQuota)

	// Statements: operators and billing read every one; an application's service account reads
	// those of the clients its application serves, with its own lines only.
	apiroute.Get(g, "listUsageStatements", "/api/usage/statements", "List closed usage statements", s.listStatements)
	apiroute.Get(g, "getUsageStatement", "/api/usage/statements/{clientId}/{period}",
		"Get a client's usage statement of a month (open, closing or closed)", s.getStatement)
	registerStatementCSV(g, s)
	apiroute.Post(g, "recordUsageAdjustment", "/api/usage/adjustments", "Record a usage adjustment", http.StatusCreated, s.recordAdjustment)
	apiroute.Get(g, "listUsageAdjustments", "/api/usage/adjustments", "List usage adjustments", s.listAdjustments)
}

// confinement resolves and checks what an item or a check names, memoised for one request: an
// application-scoped caller reaches only its own applications' meters (checked on the code's
// first segment before the meter is looked up, so it cannot learn whether another application's
// meter exists), and the client must exist, be reachable by the caller and be served by the
// meter's application.
//
// Not safe for concurrent use; build one per request.
type confinement struct {
	s       *State
	ac      *auth.AuthContext
	scope   *sdk.AppScope
	meters  map[string]*meter.Meter
	clients map[string]*client.Client
	served  map[[2]string]bool
}

func (s *State) confine(ac *auth.AuthContext) *confinement {
	return &confinement{
		s: s, ac: ac, scope: sdk.NewAppScope(s.Apps),
		meters: map[string]*meter.Meter{}, clients: map[string]*client.Client{}, served: map[[2]string]bool{},
	}
}

// The refusal codes of an item (contract section 4) and of a check.
const (
	CodeAccepted        = "ACCEPTED"
	CodeDuplicate       = "DUPLICATE"
	CodeMeterNotFound   = "METER_NOT_FOUND"
	CodeMeterNotOwned   = "METER_NOT_OWNED"
	CodeClientNotFound  = "CLIENT_NOT_FOUND"
	CodeClientForbidden = "CLIENT_FORBIDDEN"
	CodeInvalidItem     = "INVALID_ITEM"
)

// refusal is why an item or a check is refused: a code and a message.
type refusal struct{ code, message string }

// meter resolves a meter code the caller may record on. A nil meter comes with a refusal.
func (c *confinement) meter(ctx context.Context, code string) (*meter.Meter, *refusal, error) {
	seg, err := meter.ParseCode(code)
	if err != nil {
		return nil, &refusal{CodeInvalidItem, err.Error()}, nil
	}
	ok, err := c.scope.CanAccessCode(ctx, c.ac, seg.Application)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, &refusal{CodeMeterNotOwned, "the meter " + code + " belongs to an application this credential cannot record for"}, nil
	}
	m, seen := c.meters[code]
	if !seen {
		if m, err = c.s.Meters.FindByCode(ctx, code); err != nil {
			return nil, nil, usecase.Internal("REPO", "meter lookup failed", err)
		}
		c.meters[code] = m
	}
	if m == nil {
		return nil, &refusal{CodeMeterNotFound, "no meter " + code + " is synced: sync the application's meters before recording on them"}, nil
	}
	return m, nil, nil
}

// client resolves a client code (its identifier, or its clt_ id) the caller reaches and the
// meter's application serves.
func (c *confinement) client(ctx context.Context, code string, m *meter.Meter) (*client.Client, *refusal, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, &refusal{CodeInvalidItem, "clientCode is required"}, nil
	}
	cl, seen := c.clients[code]
	if !seen {
		var err error
		if cl, err = c.s.Clients.FindByIdentifier(ctx, code); err != nil {
			return nil, nil, usecase.Internal("REPO", "client lookup failed", err)
		}
		if cl == nil && strings.HasPrefix(code, "clt_") {
			if cl, err = c.s.Clients.FindByID(ctx, code); err != nil {
				return nil, nil, usecase.Internal("REPO", "client lookup failed", err)
			}
		}
		c.clients[code] = cl
	}
	if cl == nil {
		return nil, &refusal{CodeClientNotFound, "no client " + code}, nil
	}
	if !c.ac.CanAccessClient(string(cl.ID)) {
		return nil, &refusal{CodeClientForbidden, "this credential does not reach the client " + code}, nil
	}
	key := [2]string{m.ApplicationID, string(cl.ID)}
	served, seen := c.served[key]
	if !seen {
		cfg, err := c.s.ClientConfigs.FindByApplicationAndClient(ctx, m.ApplicationID, string(cl.ID))
		if err != nil {
			return nil, nil, usecase.Internal("REPO", "application client lookup failed", err)
		}
		served = cfg != nil && cfg.Enabled
		c.served[key] = served
	}
	if !served {
		return nil, &refusal{CodeClientForbidden, "the application " + m.ApplicationCode + " does not serve the client " + code}, nil
	}
	return cl, nil, nil
}
