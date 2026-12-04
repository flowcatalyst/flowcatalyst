package grantstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A pending consent (docs/mcp-auth-spec.md section 4.6) is an authorization
// request of a client identified by a metadata document, held between
// /oauth/authorize and the person's answer on /oauth/consent. It lives in
// oauth_oidc_payloads (type "Consent", id "Consent:{id}"), is bound to the
// signed-in principal, expires after 10 minutes and is used once.

const (
	consentPayloadType = "Consent"
	consentExpiry      = 10 * time.Minute
)

// PendingConsent is what the consent page shows and what Allow issues.
type PendingConsent struct {
	// ID is the random, unguessable handle in the consent page's address.
	ID          string
	PrincipalID string
	ClientID    string
	// ClientName is the document's client_name: the client's own claim.
	ClientName  string
	RedirectURI string
	// FlowScopes are the OIDC flow scopes asked for (openid, offline_access…).
	FlowScopes []string
	// Permissions are the permissions the token will carry, as shown.
	Permissions []string
	// Resource is the canonical URI of the resource; ResourceName and
	// ApplicationCode describe it on the page.
	Resource            string
	ResourceName        string
	ApplicationCode     string
	State               string
	Nonce               *string
	CodeChallenge       *string
	CodeChallengeMethod *string
	AuthTime            time.Time
	ExpiresAt           time.Time
}

type consentPayload struct {
	PrincipalID         string   `json:"principalId"`
	ClientID            string   `json:"clientId"`
	ClientName          string   `json:"clientName"`
	RedirectURI         string   `json:"redirectUri"`
	FlowScopes          []string `json:"flowScopes"`
	Permissions         []string `json:"permissions"`
	Resource            string   `json:"resource"`
	ResourceName        string   `json:"resourceName"`
	ApplicationCode     string   `json:"applicationCode"`
	State               string   `json:"state"`
	Nonce               *string  `json:"nonce,omitempty"`
	CodeChallenge       *string  `json:"codeChallenge,omitempty"`
	CodeChallengeMethod *string  `json:"codeChallengeMethod,omitempty"`
	AuthTime            int64    `json:"authTime,omitempty"`
}

// ConsentRepository persists pending consents.
type ConsentRepository struct{ pool *pgxpool.Pool }

// NewConsentRepository wires the repo against pool.
func NewConsentRepository(pool *pgxpool.Pool) *ConsentRepository {
	return &ConsentRepository{pool: pool}
}

func consentID(id string) string { return consentPayloadType + ":" + id }

// Insert stores c for 10 minutes and sets its ExpiresAt.
func (r *ConsentRepository) Insert(ctx context.Context, c *PendingConsent) error {
	now := time.Now().UTC()
	c.ExpiresAt = now.Add(consentExpiry)
	payload, err := json.Marshal(consentPayload{
		PrincipalID: c.PrincipalID, ClientID: c.ClientID, ClientName: c.ClientName,
		RedirectURI: c.RedirectURI, FlowScopes: c.FlowScopes, Permissions: c.Permissions,
		Resource: c.Resource, ResourceName: c.ResourceName, ApplicationCode: c.ApplicationCode,
		State: c.State, Nonce: c.Nonce, CodeChallenge: c.CodeChallenge,
		CodeChallengeMethod: c.CodeChallengeMethod, AuthTime: unixOrZero(c.AuthTime),
	})
	if err != nil {
		return fmt.Errorf("marshal consent payload: %w", err)
	}
	_, err = r.pool.Exec(ctx,
		`INSERT INTO oauth_oidc_payloads (id, type, payload, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5)`,
		consentID(c.ID), consentPayloadType, payload, c.ExpiresAt, now)
	if err != nil {
		return fmt.Errorf("insert consent: %w", err)
	}
	return nil
}

// Find returns the still-valid consent id made for principalID, or (nil,
// nil).
func (r *ConsentRepository) Find(ctx context.Context, id, principalID string) (*PendingConsent, error) {
	return r.scan(id, r.pool.QueryRow(ctx,
		`SELECT payload, expires_at FROM oauth_oidc_payloads
		WHERE id = $1 AND type = $2 AND expires_at > NOW() AND payload->>'principalId' = $3`,
		consentID(id), consentPayloadType, principalID))
}

// Consume atomically deletes and returns the still-valid consent id made for
// principalID (single use), or (nil, nil). Another principal's request leaves
// the consent in place.
func (r *ConsentRepository) Consume(ctx context.Context, id, principalID string) (*PendingConsent, error) {
	return r.scan(id, r.pool.QueryRow(ctx,
		`DELETE FROM oauth_oidc_payloads
		WHERE id = $1 AND type = $2 AND expires_at > NOW() AND payload->>'principalId' = $3
		RETURNING payload, expires_at`,
		consentID(id), consentPayloadType, principalID))
}

func (r *ConsentRepository) scan(id string, row pgx.Row) (*PendingConsent, error) {
	var raw []byte
	var expires time.Time
	if err := row.Scan(&raw, &expires); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("load consent: %w", err)
	}
	var p consentPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("unmarshal consent payload: %w", err)
	}
	return &PendingConsent{
		ID: id, PrincipalID: p.PrincipalID, ClientID: p.ClientID, ClientName: p.ClientName,
		RedirectURI: p.RedirectURI, FlowScopes: p.FlowScopes, Permissions: p.Permissions,
		Resource: p.Resource, ResourceName: p.ResourceName, ApplicationCode: p.ApplicationCode,
		State: p.State, Nonce: p.Nonce, CodeChallenge: p.CodeChallenge,
		CodeChallengeMethod: p.CodeChallengeMethod, AuthTime: timeOrZero(p.AuthTime),
		ExpiresAt: expires.UTC(),
	}, nil
}
