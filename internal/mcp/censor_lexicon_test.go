package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCensorLexiconToolsRegistered(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	if !strings.Contains(names["inspect_censor_lexicon"], "Administrator only") {
		t.Fatalf("inspect description %q", names["inspect_censor_lexicon"])
	}
	if !strings.Contains(names["update_censor_lexicon"], "shit") {
		t.Fatalf("update description %q", names["update_censor_lexicon"])
	}
}

func TestCensorLexiconToolsStayOffLive(t *testing.T) {
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	names := listedToolDescriptions(t, srv)
	if _, ok := names["inspect_censor_lexicon"]; ok {
		t.Fatal("Live catalog exposed inspect_censor_lexicon")
	}
	if _, ok := names["update_censor_lexicon"]; ok {
		t.Fatal("Live catalog exposed update_censor_lexicon")
	}
}

func TestCensorLexiconRequiresAdmin(t *testing.T) {
	if _, _, err := inspectCensorLexicon(nil)(context.Background(), nil, &struct{}{}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("inspect auth: %v", err)
	}
	user := pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true}
	ctx := withToken(context.Background(), &db.APIToken{UserID: user, Scopes: []string{"mcp:read"}})
	if _, _, err := updateCensorLexicon(nil)(ctx, nil, &censorLexiconUpdateArgs{Remove: []string{"shit"}}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("update write: %v", err)
	}
}

func TestCensorLexiconViewMarksRemoval(t *testing.T) {
	view := censorLexiconView(runtimecfg.Snapshot{
		"censor.enabled":  true,
		"censor.moderate": true,
		"censor.mild":     false,
		"censor.extra":    "yeet",
		"censor.allow":    "shit",
	})
	if view["allow"] != "shit" || view["extra"] != "yeet" || view["enabled"] != true || view["moderate"] != true {
		t.Fatalf("view=%v", view)
	}
	words, ok := view["words"].([]censor.Entry)
	if !ok {
		t.Fatalf("words type %T", view["words"])
	}
	var shit, yeet, hell censor.Entry
	for _, word := range words {
		switch word.Word {
		case "shit":
			shit = word
		case "yeet":
			yeet = word
		case "hell":
			hell = word
		}
	}
	if shit.List != "moderate" || shit.Active || !shit.Removed {
		t.Fatalf("shit %+v", shit)
	}
	if yeet.List != "extra" || !yeet.Active || yeet.Removed {
		t.Fatalf("yeet %+v", yeet)
	}
	if hell.List != "mild" || hell.Active || hell.Removed {
		t.Fatalf("hell %+v", hell)
	}
}

func listedToolDescriptions(t *testing.T, srv *mcpsdk.Server) map[string]string {
	t.Helper()
	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, tool := range listed.Tools {
		names[tool.Name] = tool.Description
	}
	return names
}
