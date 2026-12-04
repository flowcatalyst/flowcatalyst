// Package api is mail's HTTP layer (docs/mail-spec.md): the ingest of MAIL rows, the provider
// callbacks, and the operator's routes.
package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	mailops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

const tag = "mail"

// PermIngest is the permission of POST /api/mail/batch, held by platform:application-service.
const PermIngest = "platform:messaging:batch:mail-write"

// IngestPath is the ingest endpoint, the API path of the MAIL outbox item type.
const IngestPath = "/api/mail/batch"

// State holds what the mail routes need. tools/dump-spec registers them with a zero State for the
// spec only.
type State struct {
	Pool          *pgxpool.Pool
	Apps          *application.Repository
	ClientConfigs *application.ClientConfigRepo
	Clients       *client.Repository
	MailTypes     *mailtype.Repository
	UoW           *usecasepgx.UnitOfWork
	Config        mail.Config
	// Providers are the configured providers (domain registration and checks).
	Providers []provider.Provider
	// Callbacks applies a provider callback (mail.Sender.ApplyCallback); nil answers 503.
	Callbacks interface {
		ApplyCallback(ctx context.Context, cb provider.Callback) (string, error)
	}
	// Repo reads and persists the operator's records; Checker registers and checks domains.
	Repo            *mail.Repository
	Checker         mailops.DomainChecker
	SendGridWebhook *provider.SendGridWebhook
	SNS             *provider.SNSVerifier
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu       sync.Mutex
	limiters map[string]*rate.Limiter
}

func (s *State) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Register mounts the mail routes on the API.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	apiroute.Post(g, "ingestMail", IngestPath,
		"Accept outbound mail (the outbox processor's MAIL rows; accepted is not sent: the controls decide each delivery)", http.StatusOK, s.ingest)
	registerOperator(g, s)
}
