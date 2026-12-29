// Package setup holds the one-time token that creates the first admin.
package setup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// ErrBadToken means the submitted setup token does not match the one in the logs.
var ErrBadToken = errors.New("setup token does not match")

// ErrNoToken means there is no setup token to redeem.
var ErrNoToken = errors.New("setup token is not ready")

// Gate is the in-memory copy of the current setup token.
type Gate struct {
	mu    sync.Mutex
	token string
}

var (
	activeMu sync.Mutex
	active   *Gate
)

// Active returns the gate prepared at process start, or nil before Prepare.
func Active() *Gate {
	activeMu.Lock()
	defer activeMu.Unlock()
	return active
}

// Required reports whether the first admin still has to be created.
func (g *Gate) Required() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.token != ""
}

func (g *Gate) set(token string) {
	g.mu.Lock()
	g.token = token
	g.mu.Unlock()
}

// Clear forgets the token after it has been redeemed.
func (g *Gate) Clear() {
	if g == nil {
		return
	}
	g.set("")
}

// Prepare loads or creates the setup token when this OSS instance has no admin.
// An existing admin clears any leftover token and leaves registration as the admin set it.
// The token is printed on every start until it is used, so a restarted log still shows it.
func Prepare(ctx context.Context, dbc *db.DatabaseConnection) error {
	gate := &Gate{}
	activeMu.Lock()
	active = gate
	activeMu.Unlock()
	if dbc == nil || !builtin.OSSGuards() {
		return nil
	}
	admins, err := dbc.Queries(ctx).CountEnabledAdmins(ctx)
	if err != nil {
		return fmt.Errorf("count admins: %w", err)
	}
	if admins > 0 {
		if err := sqlcQueries(dbc).TokenPrepare(ctx); err != nil {
			return fmt.Errorf("clear setup token: %w", err)
		}
		return nil
	}
	fresh, err := newToken()
	if err != nil {
		return err
	}
	var stored string
	err = func() error {
		v, err := sqlcQueries(dbc).TokenPrepare2Args(ctx, fresh)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&stored, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return fmt.Errorf("store setup token: %w", err)
	}
	gate.set(stored)
	slog.Warn("REWIND SETUP TOKEN " + stored + " — open /register and create the admin account with this token. It stays valid until that account exists. Registration then turns off.")
	return nil
}

// MatchToken reports whether got is the stored setup token.
func MatchToken(stored, got string) bool {
	stored = strings.TrimSpace(stored)
	got = strings.TrimSpace(got)
	if stored == "" || len(stored) != len(got) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(got)) == 1
}

// Redeem creates the first admin with create, turns registration off, and deletes the token.
// create runs inside the transaction. A second caller finds the token already gone.
func Redeem(ctx context.Context, dbc *db.DatabaseConnection, gate *Gate, got string, emails []string, create func(q *db.Queries) (*db.User, error)) (*db.User, error) {
	if dbc == nil || create == nil {
		return nil, ErrNoToken
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var stored string
	err = func() error {
		v, err := sqlcQueries(tx).TokenRedeem(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&stored, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoToken
	}
	if err != nil {
		return nil, err
	}
	if !MatchToken(stored, got) {
		return nil, ErrBadToken
	}
	q := db.New(tx)
	user, err := create(q)
	if err != nil {
		return nil, err
	}
	if emails == nil {
		emails = []string{}
	}
	if err := q.UpsertRegistrationEnabled(ctx, &db.UpsertRegistrationEnabledParams{
		RegistrationEnabled: false,
		AdminEmails:         emails,
	}); err != nil {
		return nil, err
	}
	if err := sqlcQueries(tx).TokenRedeem2(ctx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if gate != nil {
		gate.Clear()
	}
	return user, nil
}

func newToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate setup token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
