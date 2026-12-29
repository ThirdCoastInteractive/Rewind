package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

type setCaptionImportArgs struct {
	Enabled bool `json:"enabled" jsonschema:"Import caption sidecars during asset catchup"`
	DryRun  bool `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

func registerCaptionImportTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_caption_import",
		Description: "Read whether asset catchup imports caption sidecars. Returns enabled and source env, setting, or default. Read-only.",
	}, getCaptionImport(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "set_caption_import",
		Description: "Turn caption sidecar import during asset catchup on or off. Requires mcp:write. dry_run checks the same preconditions and does not write. REWIND_DISABLE_CATCHUP_CAPTION_IMPORT=1 keeps import off.",
	}, setCaptionImport(dbc))
}

func getCaptionImport(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		enabled, source, err := readCaptionImport(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"enabled": enabled, "source": source})
	}
}

func setCaptionImport(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setCaptionImportArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *setCaptionImportArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, fmt.Errorf("enabled is required")
		}
		if err := runtimecfg.Validate(ingest.CatchupCaptionImportKey, in.Enabled); err != nil {
			return nil, nil, err
		}
		enabled, source := ingest.CaptionImportStatus(os.Getenv(ingest.DisableCatchupCaptionImportEnv), true, in.Enabled)
		if in.DryRun {
			return jsonResult(map[string]any{"enabled": enabled, "source": source})
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		raw, err := json.Marshal(in.Enabled)
		if err != nil {
			return nil, nil, err
		}
		updatedBy := pgtype.UUID{}
		if token := tokenFrom(ctx); token != nil && token.UserID.Valid {
			updatedBy = token.UserID
		}
		if _, err = dbc.Queries(ctx).SaveRuntimeSetting(ctx, &db.SaveRuntimeSettingParams{
			Key:       ingest.CatchupCaptionImportKey,
			Value:     raw,
			UpdatedBy: updatedBy,
		}); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"enabled": enabled, "source": source})
	}
}

func readCaptionImport(ctx context.Context, dbc *db.DatabaseConnection) (bool, string, error) {
	env := os.Getenv(ingest.DisableCatchupCaptionImportEnv)
	if env == "1" {
		return false, "env", nil
	}
	if dbc == nil {
		return false, "default", fmt.Errorf("database unavailable")
	}
	rows, err := dbc.Queries(ctx).ListRuntimeSettings(ctx)
	if err != nil {
		return false, "default", err
	}
	enabled, source := captionImportFromSettings(env, rows)
	return enabled, source, nil
}

func captionImportFromSettings(env string, rows []*db.RuntimeSetting) (bool, string) {
	present := false
	value := false
	for _, row := range rows {
		if row == nil || row.Key != ingest.CatchupCaptionImportKey {
			continue
		}
		present = true
		var parsed bool
		if json.Unmarshal(row.Value, &parsed) == nil {
			value = parsed
		}
	}
	return ingest.CaptionImportStatus(env, present, value)
}
