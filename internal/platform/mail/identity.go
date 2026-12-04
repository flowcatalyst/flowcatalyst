package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// DefaultSender is the sender code of an item that names none.
const DefaultSender = "default"

// From is a resolved sender identity: the From of a copy and the domain it sends on.
type From struct {
	Address string
	Name    string
	Domain  string
	// Verified is the providers the domain is verified with (provider name to its status).
	Verified map[string]provider.DomainState
}

// VerifiedWith reports whether the domain is verified with the provider.
func (s *From) VerifiedWith(name string) bool { return s.Verified[name] == provider.DomainVerified }

// ProviderStatus decodes a domain's provider_status column.
func ProviderStatus(raw json.RawMessage) map[string]provider.DomainState {
	out := map[string]provider.DomainState{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

// ResolveSender resolves an application's sender of a code for a client (nil for none), at send
// time (docs/mail-spec.md section 7.3): the client's sender on a verified domain, else the
// platform sender, else for default {applicationCode}@{platformDomain} when that domain is
// verified. Nil when none resolves.
func ResolveSender(ctx context.Context, q *dbq.Queries, applicationID, applicationCode string, clientID *string, code, platformDomain string) (*From, error) {
	try := func(client *string) (*From, error) {
		s, err := q.MailSenderFindByScope(ctx, dbq.MailSenderFindByScopeParams{ApplicationID: applicationID, ClientID: client, Code: code})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("mail sender: %w", err)
		}
		d, err := q.MailDomainFind(ctx, s.DomainID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("mail domain: %w", err)
		}
		if d.Status != "VERIFIED" {
			return nil, nil
		}
		name := ""
		if s.DisplayName != nil {
			name = *s.DisplayName
		}
		return &From{Address: s.LocalPart + "@" + d.Domain, Name: name, Domain: d.Domain, Verified: ProviderStatus(d.ProviderStatus)}, nil
	}
	if clientID != nil {
		if s, err := try(clientID); s != nil || err != nil {
			return s, err
		}
	}
	if s, err := try(nil); s != nil || err != nil {
		return s, err
	}
	if code != DefaultSender || platformDomain == "" {
		return nil, nil
	}
	d, err := q.MailDomainFindByName(ctx, platformDomain)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mail platform domain: %w", err)
	}
	if d.Status != "VERIFIED" || d.ClientID != nil {
		return nil, nil
	}
	return &From{Address: applicationCode + "@" + d.Domain, Domain: d.Domain, Verified: ProviderStatus(d.ProviderStatus)}, nil
}
