package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/usecase"
)

type exportInput struct {
	Format         string `query:"format" enum:",json,zip" doc:"Export format: json (default) or zip (signed ZIP bundle with META-INF/signature.fcsig.json)"`
	Signed         string `query:"signed" enum:",true,false" doc:"Require or disable fc-file-sig/v1 signing (defaults to signed when FC_EXPORT_SIGNING_KEY_PATH is configured)"`
	Limit          int    `query:"limit" doc:"Maximum rows to export (default 1000, max 10000)"`
	EntityType     string `query:"entityType"`
	EntityID       string `query:"entityId"`
	PrincipalID    string `query:"principalId"`
	Operation      string `query:"operation"`
	ApplicationIDs string `query:"applicationIds" doc:"CSV of application ids"`
	ClientIDs      string `query:"clientIds" doc:"CSV of client ids"`
}

type exportOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	ContentDigest      string `header:"Content-Digest"`
	SignatureManifest  string `header:"X-FC-Signature-Manifest"`
	Body               []byte
}

func registerExport(g apiroute.Group, s *State) {
	huma.Register(g.API, huma.Operation{
		OperationID: "exportAuditLogs",
		Method:      http.MethodGet,
		Path:        "/api/audit-logs/export",
		Summary:     "Export audit logs as JSON or a signed ZIP bundle",
		Tags:        []string{g.Tag},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "Audit log export payload (application/json with optional fc-file-sig/v1 headers, or application/zip carrying META-INF/signature.fcsig.json)",
				Content: map[string]*huma.MediaType{
					"application/json": {Schema: &huma.Schema{Type: "string"}},
					"application/zip":  {Schema: &huma.Schema{Type: "string", Format: "binary"}},
				},
			},
		},
	}, s.export)
}

func (s *State) export(ctx context.Context, in *exportInput) (*exportOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, viewPerm); err != nil {
		return nil, err
	}

	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "zip" {
		return nil, usecase.Validation("FORMAT_INVALID", "format must be json or zip")
	}

	wantSigned := s.ExportSigner != nil
	switch strings.ToLower(strings.TrimSpace(in.Signed)) {
	case "true":
		if s.ExportSigner == nil {
			return nil, usecase.Validation("EXPORT_SIGNING_NOT_CONFIGURED", "export signing is not configured (set FC_EXPORT_SIGNING_KEY_PATH)")
		}
		wantSigned = true
	case "false":
		wantSigned = false
	case "":
		if format == "zip" && s.ExportSigner == nil {
			return nil, usecase.Validation("EXPORT_SIGNING_NOT_CONFIGURED", "signed zip export requires export signing (set FC_EXPORT_SIGNING_KEY_PATH, or pass signed=false for an unsigned zip)")
		}
	default:
		return nil, usecase.Validation("SIGNED_INVALID", "signed must be true or false")
	}

	limit := in.Limit
	if limit < 1 || limit > 10000 {
		limit = 1000
	}

	rows, err := s.Repo.FindWithCursor(ctx, audit.CursorFilterParams{
		EntityType:          apicommon.OptStr(in.EntityType),
		EntityID:            apicommon.OptStr(in.EntityID),
		PrincipalID:         apicommon.OptStr(in.PrincipalID),
		Operation:           apicommon.OptStr(in.Operation),
		ApplicationIDs:      csv(in.ApplicationIDs),
		ClientIDs:           csv(in.ClientIDs),
		Limit:               limit,
		AccessibleClientIDs: audit.AccessibleClients(ac),
	})
	if err != nil {
		return nil, usecase.Internal("REPO", "export audit logs failed", err)
	}

	payload, err := json.Marshal(AuditLogListResponse{
		AuditLogs: apicommon.MapSlice(rows, fromEntity),
		HasMore:   false,
	})
	if err != nil {
		return nil, usecase.Internal("JSON", "marshal audit export failed", err)
	}

	now := time.Now().UTC()
	clientID := ""
	if cids := csv(in.ClientIDs); len(cids) == 1 {
		clientID = cids[0]
	}
	signOpts := pfs.ExportOptions{
		ClientID: clientID,
		Purpose:  "audit-export",
		IssuedAt: now,
		Metadata: map[string]string{
			"rowCount": strconv.Itoa(len(rows)),
		},
	}

	if format == "zip" {
		var buf bytes.Buffer
		if wantSigned {
			_, _, err = s.ExportSigner.WriteSignedZip(&buf, []sdkfs.FileInput{
				{Path: "audit-logs.json", ContentType: "application/json", Reader: bytes.NewReader(payload)},
			}, signOpts)
			if err != nil {
				return nil, usecase.Internal("SIGN", "signed zip export failed", err)
			}
		} else {
			zw := zip.NewWriter(&buf)
			hdr := &zip.FileHeader{Name: "audit-logs.json", Method: zip.Deflate, Modified: now}
			ew, err := zw.CreateHeader(hdr)
			if err != nil {
				_ = zw.Close()
				return nil, usecase.Internal("ZIP", "create zip entry failed", err)
			}
			if _, err := ew.Write(payload); err != nil {
				_ = zw.Close()
				return nil, usecase.Internal("ZIP", "write zip entry failed", err)
			}
			if err := zw.Close(); err != nil {
				return nil, usecase.Internal("ZIP", "close zip failed", err)
			}
		}
		return &exportOutput{
			ContentType:        "application/zip",
			ContentDisposition: `attachment; filename="audit-logs-export.zip"`,
			Body:               buf.Bytes(),
		}, nil
	}

	out := &exportOutput{
		ContentType:        "application/json",
		ContentDisposition: `attachment; filename="audit-logs-export.json"`,
		Body:               payload,
	}
	if wantSigned {
		hdr := http.Header{}
		if _, err := s.ExportSigner.SetDownloadHeaders(hdr, "audit-logs.json", "application/json", payload, signOpts); err != nil {
			return nil, usecase.Internal("SIGN", "audit export signing failed", err)
		}
		out.ContentDigest = hdr.Get(sdkfs.HeaderContentDigest)
		out.SignatureManifest = hdr.Get(sdkfs.HeaderSignatureManifest)
	}
	return out, nil
}
