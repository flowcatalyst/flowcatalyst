// Package mfatoken mints and validates the short-lived, single-purpose tokens
// that carry a half-authenticated user between /auth/login and the /auth/2fa/*
// endpoints:
//
//   - PurposePending — the password verified; the user must pass a 2FA
//     challenge before a session is issued.
//   - PurposeEnroll  — the password verified, but the domain requires 2FA and
//     the user has no factor yet; they must enroll before a session is issued.
//
// They are signed HS256 with a secret derived from FLOWCATALYST_APP_KEY (HKDF,
// info "fc-mfa-token-v1"; previous app keys verify during an app-key
// rotation). Two properties fall out of that choice:
//
//   - Stable across instances, restarts and JWT signing-key rotations, so a
//     token minted by one node validates on another.
//   - Never a session cookie: session cookies are HS256 too, but verified only
//     against the keyring's session keys (by kid), which this secret is not,
//     and sessiontoken refuses any token carrying the "prp" claim.
//
// (Before the keyring the secret was derived from the RSA signing key; that
// secret is accepted as a previous one for a token in flight at the upgrade.)
package mfatoken

import (
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/compactjws"
)

// Purpose is the single allowed use of a token.
type Purpose string

const (
	// PurposePending gates the 2FA challenge endpoints (verify, email challenge).
	PurposePending Purpose = "mfa_pending"
	// PurposeEnroll gates the 2FA enrollment endpoints.
	PurposeEnroll Purpose = "mfa_enroll"
)

// Issuer mints + validates tokens.
type Issuer struct {
	secret   []byte
	previous [][]byte
	issuer   string
}

// NewIssuer derives the HMAC secret from an RSA key (the pre-keyring scheme;
// tests and tools). Panics only if key is nil (a programmer error).
func NewIssuer(key *rsa.PrivateKey, issuer string) *Issuer {
	return &Issuer{secret: LegacySecret(key), issuer: issuer}
}

// LegacySecret is the secret NewIssuer derives from an RSA key.
func LegacySecret(key *rsa.PrivateKey) []byte {
	sum := sha256.Sum256(append([]byte("fc-mfa-token-v1|"), key.D.Bytes()...))
	return sum[:]
}

// HKDFInfo is the HKDF info string the MFA secret is derived from the app key with.
const HKDFInfo = "fc-mfa-token-v1"

// NewIssuerWithSecrets mints with secret and also accepts tokens signed with
// any of previous.
func NewIssuerWithSecrets(secret []byte, previous [][]byte, issuer string) *Issuer {
	return &Issuer{secret: secret, previous: previous, issuer: issuer}
}

// Claims is the validated payload.
type Claims struct {
	Subject string
	Purpose Purpose
}

// Mint signs a token for subject with the given purpose and TTL.
func (i *Issuer) Mint(subject string, purpose Purpose, ttl time.Duration) (string, error) {
	if subject == "" {
		return "", errors.New("mfatoken: subject is required")
	}
	now := time.Now().UTC()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": i.issuer,
		"sub": subject,
		"prp": string(purpose),
		"iat": now.Unix(),
		"nbf": now.Unix(),
		"exp": now.Add(ttl).Unix(),
	})
	return tok.SignedString(i.secret)
}

// Parse validates the signature, expiry, issuer and that the purpose matches
// want. Returns the claims on success.
func (i *Issuer) Parse(token string, want Purpose) (*Claims, error) {
	// Only the issued spelling verifies (compactjws): strict decoding alone
	// still skips a line break inside the signature.
	if err := compactjws.Check(token); err != nil {
		return nil, err
	}
	parsed, err := jwt.Parse(token, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method %v", t.Header["alg"])
		}
		keys := []jwt.VerificationKey{i.secret}
		for _, p := range i.previous {
			keys = append(keys, p)
		}
		return jwt.VerificationKeySet{Keys: keys}, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(i.issuer),
		// Refuse non-canonical base64url (nonzero spare bits): the 32-byte
		// signature's last character has two spare bits, so without this
		// several strings verify as the same token.
		jwt.WithStrictDecoding(),
	)
	if err != nil {
		return nil, err
	}
	mc, ok := parsed.Claims.(jwt.MapClaims)
	if !ok || !parsed.Valid {
		return nil, errors.New("mfatoken: invalid token")
	}
	sub, _ := mc["sub"].(string)
	prp, _ := mc["prp"].(string)
	if sub == "" {
		return nil, errors.New("mfatoken: missing sub")
	}
	if Purpose(prp) != want {
		return nil, fmt.Errorf("mfatoken: wrong purpose %q (want %q)", prp, want)
	}
	return &Claims{Subject: sub, Purpose: Purpose(prp)}, nil
}
