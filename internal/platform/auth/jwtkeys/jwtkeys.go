// Package jwtkeys is the platform's JWT key model: the signing algorithms it
// uses, a key of any of them, and a Set of keys that signers and verifiers
// draw from. Two Sets exist: Static (built from configuration, the keys never
// change) and the database-backed keyring in package signingkeys, whose keys
// rotate.
//
// Algorithms (JWS "alg"):
//
//	RS256      RSA PKCS#1 v1.5 + SHA-256. The default for every token.
//	EdDSA      Ed25519 (RFC 8037). Small, fast; not affected by advances in
//	           factoring. Opt-in per OAuth client for ID tokens.
//	ML-DSA-65  FIPS 204 (RFC 9802). Quantum-resistant. Opt-in per client.
//	HS256      HMAC-SHA-256. Session cookies only: verified by the platform
//	           alone, so no public key is needed, and a 256-bit HMAC key is
//	           unaffected by factoring and by quantum computers.
//
// A verifier never chooses a key by the token alone: it asks the Set for the
// keys OF THE TOKEN'S ALG (and kid), from a list of algs it accepts. An HMAC
// key is never offered for an asymmetric alg or the reverse, which is what
// rules out algorithm confusion.
package jwtkeys

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"

	"github.com/golang-jwt/jwt/v5"
)

// Algorithm names (JWS "alg").
const (
	RS256   = "RS256"
	EdDSA   = "EdDSA"
	MLDSA65 = "ML-DSA-65"
	HS256   = "HS256"
)

// Asymmetric lists the published (JWKS) algorithms, in JWKS and discovery order.
var Asymmetric = []string{RS256, EdDSA, MLDSA65}

// Key is one key: Private is *rsa.PrivateKey, ed25519.PrivateKey,
// *mldsa.PrivateKey or []byte (HS256); Public is the matching *rsa.PublicKey,
// ed25519.PublicKey, *mldsa.PublicKey, or the same []byte for HS256. Private is
// nil on a verify-only key (a retired key configured by its public half).
type Key struct {
	KID     string
	Alg     string
	Private any
	Public  any
}

// Set is a source of keys.
type Set interface {
	// Signing is the key that signs new tokens with alg.
	Signing(alg string) (Key, bool)
	// Verifying is every key that may verify a token with header alg and kid.
	// An empty kid matches every key of alg (tokens minted before kids, such as
	// older session cookies).
	Verifying(alg, kid string) []Key
	// Published is every asymmetric key a relying party may need, for the JWKS.
	Published() []Key
}

// Method is the golang-jwt signing method for alg, or nil.
func Method(alg string) jwt.SigningMethod {
	switch alg {
	case RS256:
		return jwt.SigningMethodRS256
	case EdDSA:
		return jwt.SigningMethodEdDSA
	case MLDSA65:
		return SigningMethodMLDSA65
	case HS256:
		return jwt.SigningMethodHS256
	}
	return nil
}

// ErrNoSigningKey: the Set holds no signing key for the requested alg.
var ErrNoSigningKey = errors.New("no signing key for algorithm")

// Sign signs claims with the Set's signing key for alg, stamping its kid.
// extraHeader entries (such as "typ") are added to the JOSE header.
func Sign(set Set, alg string, claims jwt.Claims, extraHeader map[string]any) (string, error) {
	k, ok := set.Signing(alg)
	if !ok || k.Private == nil {
		return "", fmt.Errorf("%w %s", ErrNoSigningKey, alg)
	}
	tok := jwt.NewWithClaims(Method(alg), claims)
	if k.KID != "" {
		tok.Header["kid"] = k.KID
	}
	maps.Copy(tok.Header, extraHeader)
	s, err := tok.SignedString(k.Private)
	if err != nil {
		return "", fmt.Errorf("encode JWT: %w", err)
	}
	return s, nil
}

// Keyfunc returns a jwt.Keyfunc offering every key of the token's alg and kid,
// for a token whose alg is one of accept. Pair it with
// jwt.WithValidMethods(accept): the Keyfunc refuses other algs as well.
func Keyfunc(set Set, accept []string) jwt.Keyfunc {
	return func(t *jwt.Token) (any, error) {
		alg, _ := t.Header["alg"].(string)
		if !slices.Contains(accept, alg) {
			return nil, fmt.Errorf("signing algorithm %q not accepted", alg)
		}
		kid, _ := t.Header["kid"].(string)
		keys := set.Verifying(alg, kid)
		if len(keys) == 0 {
			return nil, fmt.Errorf("no %s verification key for kid %q", alg, kid)
		}
		vks := make([]jwt.VerificationKey, 0, len(keys))
		for _, k := range keys {
			vks = append(vks, k.Public)
		}
		return jwt.VerificationKeySet{Keys: vks}, nil
	}
}

// ─── Static ──────────────────────────────────────────────────────────────

// Static is a Set whose keys never change: the configuration-driven Set.
type Static struct {
	signing map[string]Key
	all     []Key
}

// NewStatic builds a Set. signing holds at most one key per alg; verifyOnly
// holds retired keys still accepted (and published). A key that duplicates an
// earlier one (same alg and key material) is dropped, so a key never appears
// under two kids.
func NewStatic(signing []Key, verifyOnly []Key) *Static {
	s := &Static{signing: map[string]Key{}}
	for _, k := range signing {
		s.signing[k.Alg] = k
		s.add(k)
	}
	for _, k := range verifyOnly {
		k.Private = nil
		s.add(k)
	}
	return s
}

func (s *Static) add(k Key) {
	for _, have := range s.all {
		if have.Alg == k.Alg && SamePublic(have.Public, k.Public) {
			return
		}
	}
	s.all = append(s.all, k)
}

func (s *Static) Signing(alg string) (Key, bool) {
	k, ok := s.signing[alg]
	return k, ok
}

func (s *Static) Verifying(alg, kid string) []Key { return Filter(s.all, alg, kid) }

func (s *Static) Published() []Key { return PublishedOf(s.all) }

// Filter selects the keys of alg, and of kid when kid is non-empty. A key with
// no kid of its own (a single configured key handed over as a bare key)
// matches every kid; every keyring key has one.
func Filter(keys []Key, alg, kid string) []Key {
	var out []Key
	for _, k := range keys {
		if k.Alg == alg && (kid == "" || k.KID == "" || k.KID == kid) {
			out = append(out, k)
		}
	}
	return out
}

// PublishedOf keeps the asymmetric keys, ordered by Asymmetric, keeping the
// input order within an alg.
func PublishedOf(keys []Key) []Key {
	var out []Key
	for _, alg := range Asymmetric {
		out = append(out, Filter(keys, alg, "")...)
	}
	return out
}

// SamePublic reports whether two public keys are the same key.
func SamePublic(a, b any) bool {
	switch x := a.(type) {
	case *rsa.PublicKey:
		y, ok := b.(*rsa.PublicKey)
		return ok && x.Equal(y)
	case ed25519.PublicKey:
		y, ok := b.(ed25519.PublicKey)
		return ok && x.Equal(y)
	case *mldsa.PublicKey:
		y, ok := b.(*mldsa.PublicKey)
		return ok && x.Equal(y)
	case []byte:
		y, ok := b.([]byte)
		return ok && string(x) == string(y)
	}
	return false
}

// ─── JWK export ──────────────────────────────────────────────────────────

// JWK is a public key in JSON Web Key form.
type JWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Kid string `json:"kid,omitempty"`
	Alg string `json:"alg"`
	// RSA
	N string `json:"n,omitempty"`
	E string `json:"e,omitempty"`
	// OKP (Ed25519)
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	// AKP (ML-DSA, RFC 9802)
	Pub string `json:"pub,omitempty"`
}

// PublicJWK is k's public half as a JWK.
func PublicJWK(k Key) (JWK, error) {
	j := JWK{Use: "sig", Kid: k.KID, Alg: k.Alg}
	b64 := base64.RawURLEncoding.EncodeToString
	switch pub := k.Public.(type) {
	case *rsa.PublicKey:
		j.Kty, j.N, j.E = "RSA", b64(pub.N.Bytes()), b64(big.NewInt(int64(pub.E)).Bytes())
	case ed25519.PublicKey:
		j.Kty, j.Crv, j.X = "OKP", "Ed25519", b64(pub)
	case *mldsa.PublicKey:
		j.Kty, j.Pub = "AKP", b64(pub.Bytes())
	default:
		return JWK{}, fmt.Errorf("jwtkeys: %T is not a publishable key", k.Public)
	}
	return j, nil
}

// Thumbprint is the RFC 7638 JWK thumbprint of an asymmetric public key: the
// kid of every key the keyring generates.
func Thumbprint(pub any) (string, error) {
	j, err := PublicJWK(Key{Public: pub})
	if err != nil {
		return "", err
	}
	var members any
	switch j.Kty {
	case "RSA":
		members = struct {
			E   string `json:"e"`
			Kty string `json:"kty"`
			N   string `json:"n"`
		}{j.E, j.Kty, j.N}
	case "OKP":
		members = struct {
			Crv string `json:"crv"`
			Kty string `json:"kty"`
			X   string `json:"x"`
		}{j.Crv, j.Kty, j.X}
	case "AKP":
		// RFC 9802: alg, kty, pub.
		members = struct {
			Alg string `json:"alg"`
			Kty string `json:"kty"`
			Pub string `json:"pub"`
		}{pub.(*mldsa.PublicKey).Parameters().String(), j.Kty, j.Pub}
	}
	b, err := json.Marshal(members)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(h[:]), nil
}

// LegacyRSAKeyID is the kid the platform has always given its configured RSA
// key: the first 16 bytes of SHA-256 over the key's canonical PKIX "PUBLIC KEY"
// PEM. It depends on the key only, never on how its PEM was spelled. Imported
// keys keep it so outstanding tokens keep verifying by kid.
func LegacyRSAKeyID(pub *rsa.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		panic("marshal RSA public key: " + err.Error()) // unreachable for a parsed key
	}
	h := sha256.Sum256(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}
