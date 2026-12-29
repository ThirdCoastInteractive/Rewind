package stitch

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// markBot sets a transaction-local actor. The pool session is left alone.
// MCP callers are agents. The approved-project trigger treats both as bots.
func markBot(ctx context.Context, tx pgx.Tx, kind string) error {
	switch strings.TrimSpace(kind) {
	case "bot", "agent":
		_, err := tx.Exec(ctx, `SELECT set_config('rewind.actor', 'bot', true)`)
		return err
	default:
		return nil
	}
}

func botKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "bot", "agent":
		return true
	default:
		return false
	}
}
