package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestUploadFontToolRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	RegisterUploadFontTool(srv, nil)
	names := listedToolDescriptions(t, srv)
	desc, ok := names["upload_font"]
	if !ok {
		t.Fatal("upload_font is not registered")
	}
	if !strings.Contains(desc, "mcp:write") || !strings.Contains(strings.ToLower(desc), "administrator") {
		t.Fatalf("description %q", desc)
	}
}

func TestUploadFontGate(t *testing.T) {
	if err := uploadFontGate(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("auth: %v", err)
	}
	user := pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true}
	read := withToken(context.Background(), &db.APIToken{UserID: user, Scopes: []string{"mcp:read"}})
	if err := uploadFontGate(read, nil); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("write: %v", err)
	}
	write := withToken(context.Background(), &db.APIToken{UserID: user, Scopes: []string{"mcp:write"}})
	if err := uploadFontRequireAdmin(write, nil, user); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("admin: %v", err)
	}
}

func TestUploadFontForbiddenWritesNothing(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FONTS_DIR", root)
	user := pgtype.UUID{Bytes: uuid.MustParse("55555555-5555-5555-5555-555555555555"), Valid: true}
	ctx := withToken(context.Background(), &db.APIToken{UserID: user, Scopes: []string{"mcp:write"}})
	_, _, err := uploadFont(nil)(ctx, nil, &uploadFontArgs{FontBase64: "AAAA", Filename: "Nope.ttf"})
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("forbidden: %v", err)
	}
	ents, readErr := os.ReadDir(root)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(ents) != 0 {
		t.Fatalf("wrote %d entries", len(ents))
	}
}
