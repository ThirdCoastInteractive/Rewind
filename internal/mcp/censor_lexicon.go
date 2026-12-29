package mcp

import (
	"context"
	"fmt"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/censor"
)

func registerCensorLexiconTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "inspect_censor_lexicon",
		Description: "Administrator only: inspect strong profanity, slurs, optional moderate and mild words, and custom entries. Active indicates what would match with the filter enabled. Mild includes moderate.",
	}, inspectCensorLexicon(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_censor_lexicon",
		Description: "Administrator only: add or remove curse-filter words. Removing a built-in word excludes it even in stricter modes. Adding an optional word such as shit enables it individually. Removing a custom word deletes it. Requires mcp:write.",
	}, updateCensorLexicon(dbc))
}

func inspectCensorLexicon(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := censorLexiconAdmin(ctx, dbc, false); err != nil {
			return nil, nil, err
		}
		values, err := runtimecfg.Read(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(censorLexiconView(values))
	}
}

type censorLexiconUpdateArgs struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

func updateCensorLexicon(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *censorLexiconUpdateArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *censorLexiconUpdateArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := censorLexiconAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil || (len(in.Add) == 0 && len(in.Remove) == 0) {
			return nil, nil, fmt.Errorf("name a word to add or remove")
		}
		values, err := runtimecfg.Read(ctx, dbc)
		if err != nil {
			return nil, nil, err
		}
		extra := snapshotString(values["censor.extra"])
		allow := snapshotString(values["censor.allow"])
		for _, word := range in.Remove {
			extra, allow, err = censor.EditLexicon(extra, allow, "remove", word)
			if err != nil {
				return nil, nil, err
			}
		}
		for _, word := range in.Add {
			extra, allow, err = censor.EditLexicon(extra, allow, "add", word)
			if err != nil {
				return nil, nil, err
			}
		}
		if err = runtimecfg.Save(ctx, dbc, tokenFrom(ctx).UserID, runtimecfg.Snapshot{
			"censor.extra": extra,
			"censor.allow": allow,
		}); err != nil {
			return nil, nil, err
		}
		values["censor.extra"] = extra
		values["censor.allow"] = allow
		return jsonResult(censorLexiconView(values))
	}
}

func censorLexiconAdmin(ctx context.Context, dbc *db.DatabaseConnection, write bool) error {
	token := tokenFrom(ctx)
	if token == nil {
		return fmt.Errorf("authentication required")
	}
	if write {
		if err := requireWrite(ctx); err != nil {
			return err
		}
	}
	return runtimecfg.RequireAdmin(ctx, dbc, token.UserID)
}

func censorLexiconView(values runtimecfg.Snapshot) map[string]any {
	extra := snapshotString(values["censor.extra"])
	allow := snapshotString(values["censor.allow"])
	moderate := snapshotBool(values["censor.moderate"])
	mild := snapshotBool(values["censor.mild"])
	return map[string]any{
		"enabled":  snapshotBool(values["censor.enabled"]),
		"moderate": moderate,
		"mild":     mild,
		"extra":    extra,
		"allow":    allow,
		"words":    censor.Catalog(censor.Options{Moderate: moderate, Mild: mild, Extra: extra, Allow: allow}),
	}
}

func snapshotString(v any) string {
	s, _ := v.(string)
	return s
}

func snapshotBool(v any) bool {
	b, _ := v.(bool)
	return b
}
