package server

import (
	"context"
	"log/slog"
	"net"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"
	mailops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/pages"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// mailProviders reads the mail providers from the environment (docs/mail-spec.md section 6.6). A
// provider named without its configuration is an error the caller logs: mail is then accepted
// and held, never sent with a half-configured provider.
func mailProviders(ctx context.Context) (provider.Config, error) {
	return provider.FromEnv(ctx, os.Getenv)
}

// clientCodes resolves a client's identifier for the outcome events.
type clientCodes struct{ repo *client.Repository }

func (c clientCodes) ClientCode(ctx context.Context, id string) (string, error) {
	cl, err := c.repo.FindByID(ctx, id)
	if err != nil || cl == nil {
		return "", err
	}
	return cl.Identifier, nil
}

// mailSenderFor builds the mail record's writer: the sender loop (with providers) or, with none,
// the callback recorder of the API.
func mailSenderFor(pool *pgxpool.Pool, cfg EnvCfg, sink *platformsink.Sink, providers []provider.Provider) *mail.Sender {
	apps := application.NewRepository(pool)
	return &mail.Sender{
		Pool:      pool,
		Providers: providers,
		Ledger:    usage.NewLedger(pool, cfg.Usage.WithDefaults().GraceDays),
		Events:    sink,
		Clients:   clientCodes{repo: client.NewRepository(pool)},
		Config:    cfg.Mail,
		PlatformApplicationID: func(ctx context.Context) (string, error) {
			a, err := apps.FindByCode(ctx, platformevents.PlatformApplication)
			if err != nil || a == nil {
				return "", err
			}
			return string(a.ID), nil
		},
	}
}

// mailChecker registers and checks domains with the configured providers.
func mailChecker(providers []provider.Provider) mailops.DomainChecker {
	return mailops.DomainChecker{Providers: providers, LookupTXT: net.DefaultResolver.LookupTXT}
}

// mailState is the mail routes' state: the ingest, the operator's routes and the provider
// callbacks, whose outcomes go through the API's sink.
func mailState(ctx context.Context, cfg EnvCfg, pool *pgxpool.Pool, uow *usecasepgx.UnitOfWork, repos *repoSet, sink *platformsink.Sink) *mailapi.State {
	pc, err := mailProviders(ctx)
	if err != nil {
		slog.Error("mail: providers not configured; mail is accepted and held, domains are not registered", "err", err)
	}
	st := &mailapi.State{
		Pool: pool, Apps: repos.applicationRepo, ClientConfigs: repos.applicationClientConfigRepo,
		Clients: repos.clientRepo, MailTypes: mailtype.NewRepository(pool), UoW: uow, Config: cfg.Mail,
		Repo: mail.NewRepository(pool), Providers: pc.Providers, Checker: mailChecker(pc.Providers),
		SendGridWebhook: pc.SendGridWebhook, SNS: pc.SNS,
	}
	st.Callbacks = mailSenderFor(pool, cfg, sink, nil)
	return st
}

// mailSender builds the sender loop of the stream processor, on its leader; nil when no provider
// is configured (mail is accepted and held, then expires: decision 14).
func mailSender(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg, leader func() bool) *mail.Sender {
	pc, err := mailProviders(ctx)
	if err != nil {
		slog.Error("mail sender: providers misconfigured; mail is held and will expire", "err", err)
		return nil
	}
	if len(pc.Providers) == 0 {
		slog.Warn("mail sender: FC_MAIL_PROVIDERS is not set; mail is accepted and held until it expires")
		return nil
	}
	payloads, err := payloadstore.New(ctx, cfg.Payload, pool)
	if err != nil {
		slog.Error("mail sender: payload store not available, mail will not be sent here", "err", err)
		return nil
	}
	sink := platformsink.New().UsePayloads(payloads)
	s := mailSenderFor(pool, cfg, sink, pc.Providers)
	s.IsLeader = leader
	repo := mail.NewRepository(pool)
	uow := usecasepgx.New(pool, sink)
	checker := mailChecker(pc.Providers)
	s.CheckDomains = func(ctx context.Context) {
		ids, err := repo.Queries().MailDomainsUnverified(ctx)
		if err != nil {
			slog.Warn("mail: unverified domains not read", "err", err)
			return
		}
		for _, id := range ids {
			if _, err := usecaseop.Run(ctx, uow, mailops.CheckDomain(repo, checker), mailops.CheckDomainCommand{DomainID: id}, usecase.NewExecutionContext("")); err != nil {
				slog.Warn("mail: domain check failed", "domain_id", id, "err", err)
			}
		}
	}
	wake := make(chan struct{}, 1)
	s.Wake = wake
	go mail.ListenIngested(ctx, pool, wake)
	return s
}

// mailConsole is the console's Mail pages over the mail routes' state; nil without it.
func mailConsole(svcs *serviceSet) *pages.MailConsole {
	if svcs.mail == nil {
		return nil
	}
	return &pages.MailConsole{API: svcs.mail}
}
