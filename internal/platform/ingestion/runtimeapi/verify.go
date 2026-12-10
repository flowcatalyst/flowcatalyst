package runtimeapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/secretref"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// VerifySignatureOperationID is the OpenAPI operationId for inbound payload
// signature verification called by ingestion runtimes.
const VerifySignatureOperationID = "ingestionRuntimeVerifySignature"

const maxCachedJWKSFetchers = 512

type verifySignatureInput struct {
	ID        string `path:"id"`
	RuntimeID string `query:"runtimeId" required:"true" pattern:"^[A-Za-z0-9._:-]{1,100}$" doc:"The asking runtime, which must belong to the caller's account and carry the ingestion's kind"`
	Body      VerifySignatureRequest
}

func (s *State) verifySignature(ctx context.Context, in *verifySignatureInput) (*apicommon.Out[VerifySignatureResponse], error) {
	if err := s.requireRuntime(ctx, in.RuntimeID, VerifySignatureOperationID, in.ID); err != nil {
		return nil, err
	}
	i, err := s.requireRuntimeIngestion(ctx, in.ID, in.RuntimeID, false)
	if err != nil {
		return nil, err
	}
	sv := i.Definition.SignatureVerification
	if sv == nil {
		return nil, usecase.Validation("SIGNATURE_NOT_CONFIGURED", "ingestion "+in.ID+" does not have signatureVerification configured")
	}

	var trustMaterial []byte
	if sv.TrustSecret != nil && sv.TrustSecret.Name != "" {
		app, err := s.Resolver.ApplicationByID(ctx, string(i.ApplicationID))
		if err != nil {
			return nil, err
		}
		if app == nil {
			return nil, usecase.Internal("REPO", "ingestion's application not found", nil)
		}
		r, err := s.Config.FetchBoundSecretForIngestionRuntime(ctx, app.Code, secretsSection, sv.TrustSecret.Name, string(i.ClientID))
		if err != nil {
			if secretref.IsUnavailable(err) {
				return nil, httpcompat.NewStatusError(http.StatusServiceUnavailable, secretref.CodeUnavailable, usecase.AsError(err).Message)
			}
			if e := usecase.AsError(err); e != nil && e.Kind == usecase.KindNotFound {
				return nil, usecase.NotFound("SECRET_NOT_FOUND", "the trust secret "+sv.TrustSecret.Name+" has no value at the ingestion's client")
			}
			return nil, err
		}
		trustMaterial = []byte(r.Value)
	}

	resp, err := s.verifyAgainstConfig(ctx, i, sv, trustMaterial, in.Body)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[VerifySignatureResponse]{Body: *resp}, nil
}

func (s *State) verifyAgainstConfig(
	ctx context.Context,
	i *ingestion.Ingestion,
	sv *ingestion.SignatureVerification,
	trustMaterial []byte,
	body VerifySignatureRequest,
) (*VerifySignatureResponse, error) {
	rawPayloadB64 := strings.TrimSpace(body.PayloadBase64)
	if rawPayloadB64 == "" {
		return nil, usecase.Validation("PAYLOAD_REQUIRED", "payloadBase64 is required")
	}
	payloadBytes, err := base64.StdEncoding.DecodeString(rawPayloadB64)
	if err != nil {
		return nil, usecase.Validation("INVALID_BASE64", "payloadBase64 is not valid base64")
	}

	var sigBytes []byte
	rawSigB64 := strings.TrimSpace(body.SignatureBase64)
	if !sv.Attached {
		if rawSigB64 == "" {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "detached signature is required")
		}
	}
	if rawSigB64 != "" {
		sigBytes, err = base64.StdEncoding.DecodeString(rawSigB64)
		if err != nil {
			return nil, usecase.Validation("INVALID_BASE64", "signatureBase64 is not valid base64")
		}
	}

	var keySource sdkfs.KeySource
	if sv.Format == ingestion.SigFormatFCSigV1 && sv.JWKSURL != "" {
		u, parseErr := url.Parse(sv.JWKSURL)
		if parseErr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "jwksUrl must be an https URL without credentials or fragments")
		}
		fetcher := s.jwksFetcher(sv.JWKSURL)
		if len(trustMaterial) > 0 {
			staticKS, jwksErr := sdkfs.ParseJWKS(trustMaterial)
			if jwksErr != nil {
				return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", jwksErr.Error())
			}
			keySource = compositeKeySource{primary: staticKS, secondary: fetcher}
		} else {
			keySource = fetcher
		}
	}

	res, err := pfs.Verify(ctx, pfs.VerifyRequest{
		Format:          sv.Format,
		Policy:          sv.Policy,
		Attached:        sv.Attached,
		Payload:         payloadBytes,
		Signature:       sigBytes,
		Filename:        body.Filename,
		TrustMaterial:   trustMaterial,
		KeySource:       keySource,
		ExpectedIssuer:  sv.ExpectedIssuer,
		ExpectedPurpose: sv.ExpectedPurpose,
		PinFingerprint:  sv.PinFingerprint,
		TrustAsCA:       sv.TrustAsCA,
		AllowLegacySHA1: sv.AllowLegacySHA1,
		Now:             s.now(),
	})
	if err != nil {
		if sdkfs.ReasonOf(err) == sdkfs.ReasonKeyUnavailable {
			if strings.Contains(err.Error(), netguard.ErrBlocked.Error()) {
				return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", err.Error())
			}
			return nil, httpcompat.NewStatusError(http.StatusServiceUnavailable, "JWKS_UNAVAILABLE", err.Error())
		}
		if pfs.IsSignatureError(err) {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", err.Error())
		}
		return nil, usecase.Internal("SIGNATURE_VERIFY", "signature verification failed", err)
	}

	// H-5: Reject cross-tenant fcsig-v1 replay when a manifest carries a clientId
	// belonging to another client, while still permitting partner manifests that
	// omit clientId.
	if res.Manifest != nil && res.Manifest.Payload.ClientID != "" && res.Manifest.Payload.ClientID != string(i.ClientID) {
		return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID",
			fmt.Sprintf("fcsig-v1: client_mismatch: manifest clientId %q does not match ingestion client %q",
				res.Manifest.Payload.ClientID, string(i.ClientID)))
	}

	resp := &VerifySignatureResponse{
		Valid:          true,
		Format:         res.Format,
		Hybrid:         res.Hybrid,
		SignerIdentity: res.SignerIdentity,
		Algorithms:     res.Algorithms,
	}

	if sv.Attached {
		switch res.Format {
		case pfs.FormatFCSigV1:
			extracted, extractErr := extractSignedZipPayload(payloadBytes, res.Manifest, body.Filename)
			if extractErr != nil {
				return nil, extractErr
			}
			resp.ContentBase64 = base64.StdEncoding.EncodeToString(extracted)
		default:
			if len(res.Content) > 0 {
				resp.ContentBase64 = base64.StdEncoding.EncodeToString(res.Content)
			}
		}
	}

	return resp, nil
}

func extractSignedZipPayload(zipBytes []byte, vm *sdkfs.VerifiedManifest, filename string) ([]byte, error) {
	if vm == nil || len(vm.Payload.Files) == 0 {
		return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "signed ZIP manifest contains no files")
	}
	var target *sdkfs.FileDigest
	switch {
	case filename != "":
		for idx := range vm.Payload.Files {
			if vm.Payload.Files[idx].Path == filename {
				target = &vm.Payload.Files[idx]
				break
			}
		}
		if target == nil {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID",
				fmt.Sprintf("signed ZIP does not contain file %q", filename))
		}
	case len(vm.Payload.Files) == 1:
		target = &vm.Payload.Files[0]
	default:
		return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID",
			fmt.Sprintf("signed ZIP contains %d files; specify filename or provide a single-file bundle", len(vm.Payload.Files)))
	}

	if target.SizeBytes > pfs.DefaultMaxAttachedBytes {
		return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID",
			fmt.Sprintf("signed ZIP entry %q exceeds max extracted size (%d bytes)", target.Path, pfs.DefaultMaxAttachedBytes))
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "open signed ZIP: "+err.Error())
	}
	for _, zf := range zr.File {
		if zf.Name != target.Path {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "open signed ZIP entry: "+err.Error())
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, target.SizeBytes+1))
		_ = rc.Close()
		if readErr != nil {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "read signed ZIP entry: "+readErr.Error())
		}
		if int64(len(data)) != target.SizeBytes {
			return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID", "signed ZIP entry size mismatch")
		}
		return data, nil
	}
	return nil, httpcompat.NewStatusError(http.StatusUnprocessableEntity, "SIGNATURE_INVALID",
		fmt.Sprintf("signed ZIP entry %q not found", target.Path))
}

func (s *State) jwksFetcher(jwksURL string) *sdkfs.JWKSFetcher {
	s.jwksMu.Lock()
	defer s.jwksMu.Unlock()
	if s.jwksFetchers == nil {
		s.jwksFetchers = make(map[string]*sdkfs.JWKSFetcher)
	}
	if f, ok := s.jwksFetchers[jwksURL]; ok {
		return f
	}
	if len(s.jwksFetchers) >= maxCachedJWKSFetchers {
		clear(s.jwksFetchers)
	}
	client := s.JWKSHTTPClient
	if client == nil {
		client = newJWKSHTTPClient()
	}
	f := sdkfs.NewJWKSFetcher(jwksURL, client)
	s.jwksFetchers[jwksURL] = f
	return f
}

func newJWKSHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           netguard.Default.DialContext(&net.Dialer{Timeout: 10 * time.Second}),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport: httpsOnlyRoundTripper{base: transport},
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type httpsOnlyRoundTripper struct {
	base http.RoundTripper
}

func (rt httpsOnlyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || !strings.EqualFold(req.URL.Scheme, "https") {
		return nil, errors.New("jwks fetch requires https")
	}
	return rt.base.RoundTrip(req)
}

type compositeKeySource struct {
	primary   sdkfs.KeySource
	secondary sdkfs.KeySource
}

func (c compositeKeySource) Key(ctx context.Context, kid string) (*sdkfs.PublicKey, error) {
	k, err := c.primary.Key(ctx, kid)
	if err != nil {
		return nil, err
	}
	if k != nil {
		return k, nil
	}
	return c.secondary.Key(ctx, kid)
}
