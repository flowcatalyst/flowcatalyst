package operations

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// The refusal codes of the operator's use cases.
const (
	CodeInvalid       = "MAIL_INVALID"
	CodeNotFound      = "MAIL_NOT_FOUND"
	CodeDomainInUse   = "MAIL_DOMAIN_IN_USE"
	CodeDomainExists  = "MAIL_DOMAIN_EXISTS"
	CodePauseExists   = "MAIL_PAUSE_EXISTS"
	CodeDomainUnowned = "MAIL_DOMAIN_NOT_THE_CLIENTS"
	maxLimit          = int64(1_000_000_000)
)

func invalid(msg string) error { return usecase.Validation(CodeInvalid, msg) }

func principal(ec usecase.ExecutionContext) *string {
	if ec.PrincipalID == "" {
		return nil
	}
	p := ec.PrincipalID
	return &p
}

func emptyNil(p *string) *string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil
	}
	v := strings.TrimSpace(*p)
	return &v
}

// ── Limits (section 5.2) ────────────────────────────────────────────────

// SetLimitCommand sets the limit of a level and its keys (ids resolved by the handler).
type SetLimitCommand struct {
	Level         string  `json:"level"`
	ClientID      *string `json:"clientId"`
	ApplicationID *string `json:"applicationId"`
	Subdomain     *string `json:"subdomain"`
	TypeID        *string `json:"typeId"`
	PerHour       *int64  `json:"perHour"`
	PerDay        *int64  `json:"perDay"`
	PerMonth      *int64  `json:"perMonth"`
	Action        string  `json:"action"`
	// ApplicationCode and TypeCode name the keys in the event.
	ApplicationCode *string `json:"applicationCode"`
	TypeCode        *string `json:"typeCode"`
}

// SetLimit creates or replaces a limit.
func SetLimit(repo *mail.Repository) usecaseop.Operation[SetLimitCommand, LimitSet] {
	return usecaseop.Operation[SetLimitCommand, LimitSet]{
		Name: "SetMailLimit",
		Validate: func(_ context.Context, c SetLimitCommand) error {
			switch c.Level {
			case "CLIENT":
				if c.ApplicationID != nil || c.Subdomain != nil || c.TypeID != nil {
					return invalid("a CLIENT limit names no application, subdomain or type")
				}
			case "APPLICATION":
				if c.ApplicationID == nil || c.Subdomain != nil || c.TypeID != nil {
					return invalid("an APPLICATION limit names the application only")
				}
			case "SUBDOMAIN":
				if c.ApplicationID == nil || c.Subdomain == nil || c.TypeID != nil {
					return invalid("a SUBDOMAIN limit names the application and the subdomain")
				}
			case "TYPE":
				if c.ApplicationID == nil || c.TypeID == nil || c.Subdomain != nil {
					return invalid("a TYPE limit names the type")
				}
			default:
				return invalid("level is CLIENT, APPLICATION, SUBDOMAIN or TYPE")
			}
			if c.PerHour == nil && c.PerDay == nil && c.PerMonth == nil {
				return invalid("set perHour, perDay or perMonth")
			}
			for _, n := range []*int64{c.PerHour, c.PerDay, c.PerMonth} {
				if n != nil && (*n < 1 || *n > maxLimit) {
					return invalid(fmt.Sprintf("a limit is 1 to %d", maxLimit))
				}
			}
			if c.Action != "DROP" && c.Action != "HOLD" {
				return invalid("action is DROP or HOLD")
			}
			return nil
		},
		Authorize: usecaseop.Public[SetLimitCommand],
		Execute: func(ctx context.Context, c SetLimitCommand, ec usecase.ExecutionContext) (usecaseop.Plan[LimitSet], error) {
			now := time.Now().UTC()
			l, err := repo.FindLimitByScope(ctx, dbq.MailLimitFindByScopeParams{
				Level: c.Level, ClientID: c.ClientID, ApplicationID: c.ApplicationID, Subdomain: c.Subdomain, TypeID: c.TypeID,
			})
			if err != nil {
				return nil, usecase.Internal("REPO", "limit lookup failed", err)
			}
			if l == nil {
				l = &mail.Limit{
					ID: tsid.Generate(tsid.MailLimit), Level: c.Level, ClientID: c.ClientID, ApplicationID: c.ApplicationID,
					Subdomain: c.Subdomain, TypeID: c.TypeID, CreatedAt: now,
				}
			}
			l.PerHour, l.PerDay, l.PerMonth, l.Action = c.PerHour, c.PerDay, c.PerMonth, c.Action
			l.UpdatedAt, l.UpdatedBy = now, principal(ec)
			ev := LimitSet{
				meta: newMeta(ec, LimitSetType, "platform.mail-limit."+l.ID), LimitID: l.ID, Level: l.Level,
				ClientID: l.ClientID, ApplicationCode: c.ApplicationCode, Subdomain: l.Subdomain, TypeCode: c.TypeCode,
				PerHour: l.PerHour, PerDay: l.PerDay, PerMonth: l.PerMonth, Action: l.Action,
			}
			return usecaseop.Save(l, mail.Limits{}, ev), nil
		},
	}
}

// RemoveLimitCommand removes a limit.
type RemoveLimitCommand struct {
	LimitID string `json:"limitId"`
}

// RemoveLimit removes a limit.
func RemoveLimit(repo *mail.Repository) usecaseop.Operation[RemoveLimitCommand, LimitRemoved] {
	return usecaseop.Operation[RemoveLimitCommand, LimitRemoved]{
		Name:      "RemoveMailLimit",
		Validate:  func(context.Context, RemoveLimitCommand) error { return nil },
		Authorize: usecaseop.Public[RemoveLimitCommand],
		Execute: func(ctx context.Context, c RemoveLimitCommand, ec usecase.ExecutionContext) (usecaseop.Plan[LimitRemoved], error) {
			l, err := repo.FindLimit(ctx, c.LimitID)
			if err != nil {
				return nil, usecase.Internal("REPO", "limit lookup failed", err)
			}
			if l == nil {
				return nil, usecase.NotFound(CodeNotFound, "no mail limit "+c.LimitID)
			}
			ev := LimitRemoved{meta: newMeta(ec, LimitRemovedType, "platform.mail-limit."+l.ID), LimitID: l.ID, Level: l.Level}
			return usecaseop.Delete(l, mail.Limits{}, ev), nil
		},
	}
}

// ── Pauses (section 5.5) ────────────────────────────────────────────────

// PauseCommand pauses an application, an application and a client, a type, or a type and a
// client (ids resolved by the handler).
type PauseCommand struct {
	ApplicationID   string  `json:"applicationId"`
	ApplicationCode string  `json:"applicationCode"`
	ClientID        *string `json:"clientId"`
	ClientCode      string  `json:"clientCode"`
	TypeID          *string `json:"typeId"`
	TypeCode        string  `json:"typeCode"`
}

// pauseEvent is the event of a pause or a resume: a type's, which the application receives, or an
// application's.
func pauseEvent(ec usecase.ExecutionContext, p *mail.Pause, typeCode, appCode, clientCode string, resumed bool) usecase.DomainEvent {
	if p.TypeID != nil {
		t := mail.TypePausedType
		if resumed {
			t = mail.TypeResumedType
		}
		m := usecase.NewEventMetadata(ec, t, mail.SourceConst, "platform.mail.pause."+p.ID)
		clientID := ""
		if p.ClientID != nil {
			clientID = *p.ClientID
		}
		return mail.TypePauseEvent{Metadata: m, PauseID: p.ID, TypeCode: typeCode, ApplicationCode: appCode, ClientID: clientID, ClientCode: clientCode}
	}
	t := ApplicationPausedType
	if resumed {
		t = ApplicationResumedType
	}
	return ApplicationPause{meta: newMeta(ec, t, "platform.mail-pause."+p.ID), PauseID: p.ID, ApplicationCode: appCode, ClientID: p.ClientID}
}

// Pause pauses a scope.
func Pause(repo *mail.Repository) usecaseop.Operation[PauseCommand, usecase.DomainEvent] {
	return usecaseop.Operation[PauseCommand, usecase.DomainEvent]{
		Name: "PauseMail",
		Validate: func(_ context.Context, c PauseCommand) error {
			if c.ApplicationID == "" {
				return invalid("applicationCode is required")
			}
			return nil
		},
		Authorize: usecaseop.Public[PauseCommand],
		Execute: func(ctx context.Context, c PauseCommand, ec usecase.ExecutionContext) (usecaseop.Plan[usecase.DomainEvent], error) {
			existing, err := repo.FindPauseByScope(ctx, c.ApplicationID, c.ClientID, c.TypeID)
			if err != nil {
				return nil, usecase.Internal("REPO", "pause lookup failed", err)
			}
			if existing != nil {
				return nil, usecase.Conflict(CodePauseExists, "the scope is already paused ("+existing.ID+")")
			}
			p := &mail.Pause{
				ID: tsid.Generate(tsid.MailPause), ApplicationID: c.ApplicationID, ClientID: c.ClientID, TypeID: c.TypeID,
				Reason: "OPERATOR", CreatedAt: time.Now().UTC(), CreatedBy: principal(ec),
			}
			return usecaseop.Save(p, mail.Pauses{}, pauseEvent(ec, p, c.TypeCode, c.ApplicationCode, c.ClientCode, false)), nil
		},
	}
}

// ResumeCommand removes a pause (a surge's too).
type ResumeCommand struct {
	PauseID string `json:"pauseId"`
	// The codes for the event, resolved by the handler from the pause.
	ApplicationCode string `json:"applicationCode"`
	ClientCode      string `json:"clientCode"`
	TypeCode        string `json:"typeCode"`
}

// Resume removes a pause; the held deliveries it covered are due at once.
func Resume(repo *mail.Repository) usecaseop.Operation[ResumeCommand, usecase.DomainEvent] {
	return usecaseop.Operation[ResumeCommand, usecase.DomainEvent]{
		Name:      "ResumeMail",
		Validate:  func(context.Context, ResumeCommand) error { return nil },
		Authorize: usecaseop.Public[ResumeCommand],
		Execute: func(ctx context.Context, c ResumeCommand, ec usecase.ExecutionContext) (usecaseop.Plan[usecase.DomainEvent], error) {
			p, err := repo.FindPause(ctx, c.PauseID)
			if err != nil {
				return nil, usecase.Internal("REPO", "pause lookup failed", err)
			}
			if p == nil {
				return nil, usecase.NotFound(CodeNotFound, "no mail pause "+c.PauseID)
			}
			return usecaseop.Delete(p, mail.Pauses{}, pauseEvent(ec, p, c.TypeCode, c.ApplicationCode, c.ClientCode, true)), nil
		},
	}
}

// ── Suppressions (section 5.4) ─────────────────────────────────────────

// RemoveSuppressionCommand removes an entry of the suppression list.
type RemoveSuppressionCommand struct {
	SuppressionID string `json:"suppressionId"`
}

// RemoveSuppression removes an entry; the event does not carry the address.
func RemoveSuppression(repo *mail.Repository) usecaseop.Operation[RemoveSuppressionCommand, SuppressionRemoved] {
	return usecaseop.Operation[RemoveSuppressionCommand, SuppressionRemoved]{
		Name:      "RemoveMailSuppression",
		Validate:  func(context.Context, RemoveSuppressionCommand) error { return nil },
		Authorize: usecaseop.Public[RemoveSuppressionCommand],
		Execute: func(ctx context.Context, c RemoveSuppressionCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SuppressionRemoved], error) {
			s, err := repo.FindSuppression(ctx, c.SuppressionID)
			if err != nil {
				return nil, usecase.Internal("REPO", "suppression lookup failed", err)
			}
			if s == nil {
				return nil, usecase.NotFound(CodeNotFound, "no suppression "+c.SuppressionID)
			}
			var client *string
			if s.ClientKey != "" {
				ck := s.ClientKey
				client = &ck
			}
			ev := SuppressionRemoved{meta: newMeta(ec, SuppressionRemovedType, "platform.mail-suppression."+s.ID), SuppressionID: s.ID, ClientID: client, Reason: s.Reason}
			return usecaseop.Delete(s, mail.Suppressions{}, ev), nil
		},
	}
}

// ── Domains (section 7.1) ──────────────────────────────────────────────

// DomainChecker registers domains with the providers and checks them.
type DomainChecker struct {
	Providers []provider.Provider
	// LookupTXT is the DNS lookup (net.DefaultResolver.LookupTXT).
	LookupTXT func(ctx context.Context, name string) ([]string, error)
}

// OwnershipRecord is the TXT record that proves a domain is the client's (or the platform's).
func OwnershipRecord(domain, token string) provider.DNSRecord {
	return provider.DNSRecord{Type: "TXT", Name: "_flowcatalyst." + domain, Value: "flowcatalyst-mail-verification=" + token, Purpose: "ownership", Provider: "flowcatalyst"}
}

// Check looks up the ownership record and asks each provider for its status; the domain is
// VERIFIED when the record is found and at least one provider has it verified (decision 18). It
// reports whether the domain became verified.
func (c DomainChecker) Check(ctx context.Context, d *mail.Domain, now time.Time) bool {
	was := d.Status == "VERIFIED"
	rec := OwnershipRecord(d.Domain, d.OwnershipToken)
	if c.LookupTXT != nil {
		if txts, err := c.LookupTXT(ctx, rec.Name); err == nil {
			for _, t := range txts {
				if strings.TrimSpace(t) == rec.Value {
					if d.OwnershipVerifiedAt == nil {
						d.OwnershipVerifiedAt = &now
					}
				}
			}
		}
	}
	status := mail.ProviderStatus(d.ProviderStatus)
	anyVerified := false
	for _, p := range c.Providers {
		st, err := p.DomainStatus(ctx, d.Domain)
		if err != nil {
			continue // keep what was known
		}
		status[p.Name()] = st
	}
	for _, p := range c.Providers {
		if status[p.Name()] == provider.DomainVerified {
			anyVerified = true
		}
	}
	raw, _ := json.Marshal(status)
	d.ProviderStatus = raw
	d.CheckedAt = &now
	d.UpdatedAt = now
	if d.OwnershipVerifiedAt != nil && anyVerified {
		d.Status = "VERIFIED"
		if d.VerifiedAt == nil {
			d.VerifiedAt = &now
		}
	} else {
		d.Status = "PENDING"
	}
	return !was && d.Status == "VERIFIED"
}

// CreateDomainCommand adds a sending domain for a client (nil: the platform's own).
type CreateDomainCommand struct {
	Domain   string  `json:"domain"`
	ClientID *string `json:"clientId"`
}

// CreateDomain adds a domain, registers it with every configured provider and stores the records
// to publish.
func CreateDomain(repo *mail.Repository, checker DomainChecker) usecaseop.Operation[CreateDomainCommand, DomainEvent] {
	return usecaseop.Operation[CreateDomainCommand, DomainEvent]{
		Name: "CreateMailDomain",
		Validate: func(_ context.Context, c CreateDomainCommand) error {
			if err := mail.CheckAddress("x@" + strings.ToLower(strings.TrimSpace(c.Domain))); err != nil {
				return invalid("domain is a domain name with a dot")
			}
			return nil
		},
		Authorize: usecaseop.Public[CreateDomainCommand],
		Execute: func(ctx context.Context, c CreateDomainCommand, ec usecase.ExecutionContext) (usecaseop.Plan[DomainEvent], error) {
			name := strings.ToLower(strings.TrimSpace(c.Domain))
			existing, err := repo.FindDomainByName(ctx, name)
			if err != nil {
				return nil, usecase.Internal("REPO", "domain lookup failed", err)
			}
			if existing != nil {
				return nil, usecase.Conflict(CodeDomainExists, "the domain "+name+" is registered")
			}
			token := make([]byte, 16)
			if _, err := rand.Read(token); err != nil {
				return nil, usecase.Internal("RANDOM", "token", err)
			}
			now := time.Now().UTC()
			d := &mail.Domain{
				ID: tsid.Generate(tsid.MailDomain), Domain: name, ClientID: c.ClientID, OwnershipToken: hex.EncodeToString(token),
				Status: "PENDING", CreatedAt: now, UpdatedAt: now, CreatedBy: principal(ec),
			}
			records := []provider.DNSRecord{OwnershipRecord(name, d.OwnershipToken)}
			status := map[string]provider.DomainState{}
			for _, p := range checker.Providers {
				rs, err := p.RegisterDomain(ctx, name)
				if err != nil {
					status[p.Name()] = provider.DomainFailed
					continue
				}
				status[p.Name()] = provider.DomainPending
				records = append(records, rs...)
			}
			d.DnsRecords, _ = json.Marshal(records)
			d.ProviderStatus, _ = json.Marshal(status)
			ev := DomainEvent{meta: newMeta(ec, DomainCreatedType, "platform.mail-domain."+d.ID), DomainID: d.ID, Domain: name, ClientID: d.ClientID}
			return usecaseop.Save(d, mail.Domains{}, ev), nil
		},
	}
}

// CheckDomainCommand checks a domain now.
type CheckDomainCommand struct {
	DomainID string `json:"domainId"`
}

// CheckDomain checks a domain's ownership record and provider status: the event is
// platform:mail:domain:verified when it became verified, platform:mail:domain:checked otherwise.
func CheckDomain(repo *mail.Repository, checker DomainChecker) usecaseop.Operation[CheckDomainCommand, DomainEvent] {
	return usecaseop.Operation[CheckDomainCommand, DomainEvent]{
		Name:      "CheckMailDomain",
		Validate:  func(context.Context, CheckDomainCommand) error { return nil },
		Authorize: usecaseop.Public[CheckDomainCommand],
		Execute: func(ctx context.Context, c CheckDomainCommand, ec usecase.ExecutionContext) (usecaseop.Plan[DomainEvent], error) {
			d, err := repo.FindDomain(ctx, c.DomainID)
			if err != nil {
				return nil, usecase.Internal("REPO", "domain lookup failed", err)
			}
			if d == nil {
				return nil, usecase.NotFound(CodeNotFound, "no mail domain "+c.DomainID)
			}
			t := DomainCheckedType
			if checker.Check(ctx, d, time.Now().UTC()) {
				t = DomainVerifiedType
			}
			ev := DomainEvent{meta: newMeta(ec, t, "platform.mail-domain."+d.ID), DomainID: d.ID, Domain: d.Domain, ClientID: d.ClientID, Status: d.Status}
			return usecaseop.Save(d, mail.Domains{}, ev), nil
		},
	}
}

// RemoveDomainCommand removes a domain no sender names.
type RemoveDomainCommand struct {
	DomainID string `json:"domainId"`
}

// RemoveDomain removes a domain; refused while a sender names it.
func RemoveDomain(repo *mail.Repository) usecaseop.Operation[RemoveDomainCommand, DomainEvent] {
	return usecaseop.Operation[RemoveDomainCommand, DomainEvent]{
		Name:      "RemoveMailDomain",
		Validate:  func(context.Context, RemoveDomainCommand) error { return nil },
		Authorize: usecaseop.Public[RemoveDomainCommand],
		Execute: func(ctx context.Context, c RemoveDomainCommand, ec usecase.ExecutionContext) (usecaseop.Plan[DomainEvent], error) {
			d, err := repo.FindDomain(ctx, c.DomainID)
			if err != nil {
				return nil, usecase.Internal("REPO", "domain lookup failed", err)
			}
			if d == nil {
				return nil, usecase.NotFound(CodeNotFound, "no mail domain "+c.DomainID)
			}
			n, err := repo.DomainSenders(ctx, d.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "sender count failed", err)
			}
			if n > 0 {
				return nil, usecase.Conflict(CodeDomainInUse, fmt.Sprintf("%d senders name the domain", n))
			}
			ev := DomainEvent{meta: newMeta(ec, DomainRemovedType, "platform.mail-domain."+d.ID), DomainID: d.ID, Domain: d.Domain, ClientID: d.ClientID}
			return usecaseop.Delete(d, mail.Domains{}, ev), nil
		},
	}
}

// ── Senders (section 7.2) ──────────────────────────────────────────────

// SetSenderCommand sets an application's sender of a code, for a client (nil: on a platform
// domain).
type SetSenderCommand struct {
	ApplicationID   string  `json:"applicationId"`
	ApplicationCode string  `json:"applicationCode"`
	ClientID        *string `json:"clientId"`
	Code            string  `json:"code"`
	LocalPart       string  `json:"localPart"`
	DisplayName     *string `json:"displayName"`
	DomainID        string  `json:"domainId"`
}

// SetSender creates or replaces a sender. A client's sender is on a domain of that client; a
// platform sender on a platform domain.
func SetSender(repo *mail.Repository) usecaseop.Operation[SetSenderCommand, SenderSet] {
	return usecaseop.Operation[SetSenderCommand, SenderSet]{
		Name: "SetMailSender",
		Validate: func(_ context.Context, c SetSenderCommand) error {
			if !mail.SenderCodeValid(c.Code) {
				return invalid("code is [a-z][a-z0-9-]*, at most 64")
			}
			if err := mail.CheckAddress(c.LocalPart + "@example.com"); err != nil {
				return invalid("localPart is the part of an address before the @")
			}
			if c.DisplayName != nil {
				if err := mail.CheckText(*c.DisplayName, mail.MaxDisplayName); err != nil {
					return invalid("displayName " + err.Error())
				}
			}
			return nil
		},
		Authorize: usecaseop.Public[SetSenderCommand],
		Execute: func(ctx context.Context, c SetSenderCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SenderSet], error) {
			d, err := repo.FindDomain(ctx, c.DomainID)
			if err != nil {
				return nil, usecase.Internal("REPO", "domain lookup failed", err)
			}
			if d == nil {
				return nil, usecase.NotFound(CodeNotFound, "no mail domain "+c.DomainID)
			}
			if (d.ClientID == nil) != (c.ClientID == nil) || (d.ClientID != nil && *d.ClientID != *c.ClientID) {
				return nil, usecase.Validation(CodeDomainUnowned, "a client's sender is on a domain of that client; a platform sender on a platform domain")
			}
			now := time.Now().UTC()
			s, err := repo.FindSenderByScope(ctx, c.ApplicationID, c.ClientID, c.Code)
			if err != nil {
				return nil, usecase.Internal("REPO", "sender lookup failed", err)
			}
			if s == nil {
				s = &mail.SenderRecord{
					ID: tsid.Generate(tsid.MailSender), ApplicationID: c.ApplicationID, ClientID: c.ClientID, Code: c.Code, CreatedAt: now,
				}
			}
			s.LocalPart, s.DisplayName, s.DomainID = c.LocalPart, emptyNil(c.DisplayName), d.ID
			s.UpdatedAt, s.UpdatedBy = now, principal(ec)
			ev := SenderSet{
				meta: newMeta(ec, SenderSetType, "platform.mail-sender."+s.ID), SenderID: s.ID, ApplicationCode: c.ApplicationCode,
				ClientID: s.ClientID, Code: s.Code, Address: s.LocalPart + "@" + d.Domain,
			}
			return usecaseop.Save(s, mail.Senders{}, ev), nil
		},
	}
}

// RemoveSenderCommand removes a sender.
type RemoveSenderCommand struct {
	SenderID        string `json:"senderId"`
	ApplicationCode string `json:"applicationCode"`
}

// RemoveSender removes a sender.
func RemoveSender(repo *mail.Repository) usecaseop.Operation[RemoveSenderCommand, SenderRemoved] {
	return usecaseop.Operation[RemoveSenderCommand, SenderRemoved]{
		Name:      "RemoveMailSender",
		Validate:  func(context.Context, RemoveSenderCommand) error { return nil },
		Authorize: usecaseop.Public[RemoveSenderCommand],
		Execute: func(ctx context.Context, c RemoveSenderCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SenderRemoved], error) {
			s, err := repo.FindSender(ctx, c.SenderID)
			if err != nil {
				return nil, usecase.Internal("REPO", "sender lookup failed", err)
			}
			if s == nil {
				return nil, usecase.NotFound(CodeNotFound, "no mail sender "+c.SenderID)
			}
			ev := SenderRemoved{meta: newMeta(ec, SenderRemovedType, "platform.mail-sender."+s.ID), SenderID: s.ID, ApplicationCode: c.ApplicationCode, ClientID: s.ClientID, Code: s.Code}
			return usecaseop.Delete(s, mail.Senders{}, ev), nil
		},
	}
}

// ── Settings (section 5.8) ─────────────────────────────────────────────

// UpdateSettingsCommand sets an application's mail settings; a nil number returns to the default.
type UpdateSettingsCommand struct {
	ApplicationID    string `json:"applicationId"`
	ApplicationCode  string `json:"applicationCode"`
	IngestPaused     bool   `json:"ingestPaused"`
	IngestRate       *int32 `json:"ingestRate"`
	IngestBurst      *int32 `json:"ingestBurst"`
	RecipientPerHour *int32 `json:"recipientPerHour"`
	RecipientPerDay  *int32 `json:"recipientPerDay"`
}

// UpdateSettings sets an application's settings.
func UpdateSettings(repo *mail.Repository) usecaseop.Operation[UpdateSettingsCommand, SettingsUpdated] {
	return usecaseop.Operation[UpdateSettingsCommand, SettingsUpdated]{
		Name: "UpdateMailSettings",
		Validate: func(_ context.Context, c UpdateSettingsCommand) error {
			for _, n := range []*int32{c.IngestRate, c.IngestBurst, c.RecipientPerHour, c.RecipientPerDay} {
				if n != nil && (*n < 1 || *n > 1_000_000) {
					return invalid("a setting is 1 to 1000000, or null for the default")
				}
			}
			return nil
		},
		Authorize: usecaseop.Public[UpdateSettingsCommand],
		Execute: func(ctx context.Context, c UpdateSettingsCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SettingsUpdated], error) {
			st, err := repo.FindSettings(ctx, c.ApplicationID)
			if err != nil {
				return nil, usecase.Internal("REPO", "settings lookup failed", err)
			}
			st.IngestPaused, st.IngestRate, st.IngestBurst = c.IngestPaused, c.IngestRate, c.IngestBurst
			st.RecipientPerHour, st.RecipientPerDay = c.RecipientPerHour, c.RecipientPerDay
			st.UpdatedAt, st.UpdatedBy = time.Now().UTC(), principal(ec)
			ev := SettingsUpdated{
				meta: newMeta(ec, SettingsUpdatedType, "platform.mail-settings."+c.ApplicationID), ApplicationCode: c.ApplicationCode,
				IngestPaused: c.IngestPaused, IngestRate: c.IngestRate, IngestBurst: c.IngestBurst,
				RecipientPerHour: c.RecipientPerHour, RecipientPerDay: c.RecipientPerDay,
			}
			return usecaseop.Save(st, mail.Settings{}, ev), nil
		},
	}
}
