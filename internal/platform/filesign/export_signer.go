package filesign

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
)

// ExportSignerConfig configures optional outbound export signing for the platform.
// When ClassicalKeyPath and ClassicalKeyPEM are both empty, export signing is disabled
// (nil ExportSigner returned without error).
type ExportSignerConfig struct {
	Issuer string

	// Classical signing key (Ed25519 or RSA >= 2048 bits, PKCS#8 PEM).
	ClassicalKeyPath string
	ClassicalKeyPEM  string
	ClassicalKeyID   string

	// Optional ML-DSA-65 signing key (FIPS 204, PKCS#8 PEM) for opt-in PQ hybrid exports.
	MLDSAKeyPath string
	MLDSAKeyPEM  string
	MLDSAKeyID   string

	// Optional retired public JWKS (path or inline JSON) for zero-downtime key rotation.
	PreviousJWKSPath string
	PreviousJWKSJSON string
}

// ExportSigner signs outbound platform exports (ZIP bundles and HTTP responses) and serves
// the public verification JWKS at /.well-known/file-signing-keys.json.
type ExportSigner struct {
	issuer  string
	signers []*sdkfs.SigningKey
	keys    *sdkfs.KeySet
	hybrid  bool
}

// NewExportSigner builds an ExportSigner from cfg.
// Returns (nil, nil) when no classical signing key is configured (opt-in, disabled by default).
func NewExportSigner(cfg ExportSignerConfig) (*ExportSigner, error) {
	classicalPEM, err := loadPEM(cfg.ClassicalKeyPath, cfg.ClassicalKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("export signing classical key: %w", err)
	}
	mldsaPEM, err := loadPEM(cfg.MLDSAKeyPath, cfg.MLDSAKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("export signing ML-DSA key: %w", err)
	}
	if len(classicalPEM) == 0 {
		if len(mldsaPEM) > 0 {
			return nil, errors.New("export signing: FC_EXPORT_SIGNING_MLDSA_KEY(_PATH) requires a classical key (FC_EXPORT_SIGNING_KEY(_PATH)) for hybrid signing")
		}
		return nil, nil
	}

	classicalKID := strings.TrimSpace(cfg.ClassicalKeyID)
	parseClassicalKID := classicalKID
	if parseClassicalKID == "" {
		parseClassicalKID = "derived-placeholder"
	}
	classicalKey, err := sdkfs.ParsePrivateKeyPEM(parseClassicalKID, classicalPEM)
	if err != nil {
		return nil, fmt.Errorf("export signing classical key: %w", err)
	}
	if classicalKey.Alg != sdkfs.AlgEdDSA && classicalKey.Alg != sdkfs.AlgRS256 {
		return nil, fmt.Errorf("export signing classical key must be Ed25519 or RSA, got %s", classicalKey.Alg)
	}
	if classicalKID == "" {
		derived, err := derivedPublicKID("exp-cl-", classicalKey.Public())
		if err != nil {
			return nil, fmt.Errorf("export signing classical key: %w", err)
		}
		classicalKey.KID = derived
	}

	signers := []*sdkfs.SigningKey{classicalKey}
	ks, err := sdkfs.NewKeySet(classicalKey.Public())
	if err != nil {
		return nil, err
	}

	hybrid := false
	if len(mldsaPEM) > 0 {
		pqKID := strings.TrimSpace(cfg.MLDSAKeyID)
		parsePQKID := pqKID
		if parsePQKID == "" {
			parsePQKID = "derived-placeholder"
		}
		pqKey, err := sdkfs.ParsePrivateKeyPEM(parsePQKID, mldsaPEM)
		if err != nil {
			return nil, fmt.Errorf("export signing ML-DSA key: %w", err)
		}
		if pqKey.Alg != sdkfs.AlgMLDSA65 {
			return nil, fmt.Errorf("export signing ML-DSA key must be ML-DSA-65, got %s", pqKey.Alg)
		}
		if pqKID == "" {
			derived, err := derivedPublicKID("exp-pq-", pqKey.Public())
			if err != nil {
				return nil, fmt.Errorf("export signing ML-DSA key: %w", err)
			}
			pqKey.KID = derived
		}
		if pqKey.KID == classicalKey.KID {
			return nil, fmt.Errorf("export signing: classical and ML-DSA keys must have distinct kids (%q)", pqKey.KID)
		}
		signers = append(signers, pqKey)
		if err := ks.Add(pqKey.Public()); err != nil {
			return nil, err
		}
		hybrid = true
	}

	prevJWKS, err := loadPEM(cfg.PreviousJWKSPath, cfg.PreviousJWKSJSON)
	if err != nil {
		return nil, fmt.Errorf("export signing previous JWKS: %w", err)
	}
	if len(prevJWKS) > 0 {
		if err := mergePreviousJWKS(ks, prevJWKS); err != nil {
			return nil, fmt.Errorf("export signing previous JWKS: %w", err)
		}
	}

	issuer := strings.TrimSpace(cfg.Issuer)
	if issuer == "" {
		issuer = "flowcatalyst"
	}

	return &ExportSigner{
		issuer:  issuer,
		signers: signers,
		keys:    ks,
		hybrid:  hybrid,
	}, nil
}

func mergePreviousJWKS(dst *sdkfs.KeySet, prevJWKS []byte) error {
	var doc struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(prevJWKS, &doc); err != nil {
		return err
	}
	for _, raw := range doc.Keys {
		k, err := sdkfs.ParseJWK(raw)
		if err != nil {
			return err
		}
		if k == nil {
			continue
		}
		existing, err := dst.Key(context.Background(), k.KID)
		if err != nil {
			return err
		}
		// Active keys win on kid collision; retired keys with distinct kids are added.
		if existing == nil {
			if err := dst.Add(k); err != nil {
				return err
			}
		}
	}
	return nil
}

// Hybrid reports whether this signer produces classical + ML-DSA-65 hybrid signatures.
func (s *ExportSigner) Hybrid() bool { return s != nil && s.hybrid }

// Issuer returns the configured issuer claim written into export manifests.
func (s *ExportSigner) Issuer() string {
	if s == nil {
		return ""
	}
	return s.issuer
}

// PublicKeySet returns the public KeySet served at /.well-known/file-signing-keys.json.
func (s *ExportSigner) PublicKeySet() *sdkfs.KeySet {
	if s == nil {
		return nil
	}
	return s.keys
}

// JWKSHandler returns the HTTP handler for GET /.well-known/file-signing-keys.json.
func (s *ExportSigner) JWKSHandler() http.Handler {
	return sdkfs.ServeKeysHandler(s.keys)
}

// ExportOptions carries optional metadata for a signed export.
type ExportOptions struct {
	ClientID string
	Purpose  string
	Metadata map[string]string
	IssuedAt time.Time
}

// WriteSignedZip writes one or more files plus META-INF/signature.fcsig.json as a signed ZIP archive.
func (s *ExportSigner) WriteSignedZip(w io.Writer, files []sdkfs.FileInput, opts ExportOptions) (*sdkfs.Envelope, []byte, error) {
	if s == nil {
		return nil, nil, errors.New("export signing is not configured")
	}
	return sdkfs.WriteSignedZip(w, s.signers, files, sdkfs.SignOptions{
		Issuer:   s.issuer,
		ClientID: opts.ClientID,
		Purpose:  opts.Purpose,
		Metadata: opts.Metadata,
		IssuedAt: opts.IssuedAt,
	})
}

// SignBytes signs a single in-memory export payload and returns its FileDigest and raw envelope JSON.
func (s *ExportSigner) SignBytes(filename, contentType string, data []byte, opts ExportOptions) (sdkfs.FileDigest, []byte, error) {
	if s == nil {
		return sdkfs.FileDigest{}, nil, errors.New("export signing is not configured")
	}
	fd, err := sdkfs.DigestReader(filename, contentType, bytes.NewReader(data))
	if err != nil {
		return sdkfs.FileDigest{}, nil, err
	}
	_, envBytes, err := sdkfs.SignDigests(s.signers, []sdkfs.FileDigest{fd}, sdkfs.SignOptions{
		Issuer:   s.issuer,
		ClientID: opts.ClientID,
		Purpose:  opts.Purpose,
		Metadata: opts.Metadata,
		IssuedAt: opts.IssuedAt,
	})
	if err != nil {
		return sdkfs.FileDigest{}, nil, err
	}
	return fd, envBytes, nil
}

// SetDownloadHeaders signs data and writes RFC 9530 Content-Digest + X-FC-Signature-Manifest
// headers onto h. Returns the manifest JSON bytes as well.
func (s *ExportSigner) SetDownloadHeaders(h http.Header, filename, contentType string, data []byte, opts ExportOptions) ([]byte, error) {
	fd, envBytes, err := s.SignBytes(filename, contentType, data, opts)
	if err != nil {
		return nil, err
	}
	if err := sdkfs.SetDownloadHeaders(h, fd, envBytes); err != nil {
		return nil, err
	}
	return envBytes, nil
}

func loadPEM(path, inline string) ([]byte, error) {
	if p := strings.TrimSpace(path); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		return bytes.TrimSpace(raw), nil
	}
	if v := strings.TrimSpace(inline); v != "" {
		// Support escaped "\n" in single-line env vars (matches internal/server PEM convention).
		v = strings.ReplaceAll(v, `\n`, "\n")
		return []byte(v), nil
	}
	return nil, nil
}

func derivedPublicKID(prefix string, pub *sdkfs.PublicKey) (string, error) {
	if pub == nil {
		return "", errors.New("nil public key")
	}
	jwk := pub.JWK()
	if jwk == nil {
		return "", fmt.Errorf("unsupported public key algorithm %q", pub.Alg)
	}
	delete(jwk, "kid")
	canonical, err := json.Marshal(jwk)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return prefix + hex.EncodeToString(sum[:6]), nil
}
