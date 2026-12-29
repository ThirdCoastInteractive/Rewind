package mcp

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

func RegisterUploadFontTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "upload_font",
		Description: "Administrator only: install one .ttf or .otf (max 5 MiB) for captions and titles. Requires mcp:write. Returns family, id, source uploaded, and weights.",
	}, uploadFont(dbc))
}

type uploadFontArgs struct {
	FontBase64 string `json:"font_base64" jsonschema:"Base64-encoded .ttf or .otf. Required. At most 5 MiB."`
	Filename   string `json:"filename" jsonschema:"Original filename ending in .ttf or .otf. Required."`
}

func uploadFont(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *uploadFontArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *uploadFontArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := uploadFontGate(ctx, dbc); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.FontBase64) == "" || strings.TrimSpace(in.Filename) == "" {
			return nil, nil, fmt.Errorf("font_base64 and filename are required")
		}
		raw := strings.Map(func(r rune) rune {
			switch r {
			case ' ', '\n', '\r', '\t':
				return -1
			default:
				return r
			}
		}, in.FontBase64)
		data, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(raw)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("font_base64 is not valid base64")
		}
		face, err := typefaces.SaveUpload(data, in.Filename)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"family":  face.Family,
			"id":      face.ID,
			"source":  "uploaded",
			"weights": face.Weights,
		})
	}
}

// uploadFontGate requires mcp:write and an administrator. A missing database
// or a non-admin fails closed before any font bytes are written.
func uploadFontGate(ctx context.Context, dbc *db.DatabaseConnection) error {
	token := tokenFrom(ctx)
	if token == nil {
		return fmt.Errorf("authentication required")
	}
	if err := requireWrite(ctx); err != nil {
		return err
	}
	return uploadFontRequireAdmin(ctx, dbc, token.UserID)
}

func uploadFontRequireAdmin(ctx context.Context, dbc *db.DatabaseConnection, user pgtype.UUID) error {
	if dbc == nil {
		return fmt.Errorf("forbidden")
	}
	if err := runtimecfg.RequireAdmin(ctx, dbc, user); err != nil {
		return fmt.Errorf("forbidden")
	}
	return nil
}
