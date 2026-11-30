package authservice

// ID-token signing algorithms. RS256 is the default for every token; an OAuth
// client may choose EdDSA (Ed25519) or ML-DSA-65 (post-quantum, RFC 9802) for
// its ID tokens with oauth_clients.id_token_signed_response_alg. Access
// tokens follow Config.AccessTokenAlg; session cookies, field tokens and
// client assertions do not change with either.

import (
	"errors"
	"fmt"
	"slices"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

// Signing algorithm names (JWS "alg"), re-exported from jwtkeys.
const (
	AlgRS256   = jwtkeys.RS256
	AlgHS256   = jwtkeys.HS256
	AlgEdDSA   = jwtkeys.EdDSA
	AlgMLDSA65 = jwtkeys.MLDSA65
)

// ErrSigningAlgUnavailable: an ID token was asked for in an algorithm this
// service holds no key for. Minting fails closed rather than falling back to
// RS256: a relying party that chose another algorithm rejects RS256 anyway.
var ErrSigningAlgUnavailable = errors.New("signing algorithm not available on this server")

// IDTokenSigningAlgs lists the algorithms ID tokens can be signed with, the
// default first: what discovery advertises as id_token_signing_alg_values_supported.
func (s *AuthService) IDTokenSigningAlgs() []string {
	algs := []string{s.defaultAlg}
	if s.defaultAlg != jwtkeys.RS256 {
		return algs
	}
	for _, a := range jwtkeys.Asymmetric {
		if _, ok := s.keys.Signing(a); ok && !slices.Contains(algs, a) {
			algs = append(algs, a)
		}
	}
	return algs
}

// SupportsIDTokenAlg reports whether an ID token can be minted with alg ("" =
// the default).
func (s *AuthService) SupportsIDTokenAlg(alg string) bool {
	return alg == "" || slices.Contains(s.IDTokenSigningAlgs(), alg)
}

// signIDToken signs ID-token claims with the algorithm the client chose.
func (s *AuthService) signIDToken(claims jwt.Claims, alg string) (string, error) {
	if alg == "" {
		alg = s.defaultAlg
	}
	if !s.SupportsIDTokenAlg(alg) {
		return "", fmt.Errorf("%w: %q", ErrSigningAlgUnavailable, alg)
	}
	return jwtkeys.Sign(s.keys, alg, claims, nil)
}

// GenerateMLDSAPrivateKeyPEM mints a fresh ML-DSA-65 key as a PKCS#8 seed PEM.
func GenerateMLDSAPrivateKeyPEM() ([]byte, error) {
	k, err := jwtkeys.Generate(jwtkeys.MLDSA65)
	if err != nil {
		return nil, err
	}
	return jwtkeys.MarshalPrivate(k)
}

// ParseMLDSAPrivateKey checks that pemBytes is an ML-DSA-65 PKCS#8 seed PEM.
func ParseMLDSAPrivateKey(pemBytes []byte) (jwtkeys.Key, error) {
	return jwtkeys.ParsePrivate(jwtkeys.MLDSA65, "", pemBytes)
}
