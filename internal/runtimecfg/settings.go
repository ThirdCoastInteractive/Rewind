// Package runtimecfg supplies validated, versioned operational settings at job boundaries.
package runtimecfg

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/useragent"
)

// Snapshot is an immutable settings view carried by a running operation.
type Snapshot map[string]any
type snapshotKey struct{}

var current atomic.Value

// Defaults returns a fresh defaults map without reading deployment secrets.
func Defaults() Snapshot {
	s := Snapshot{}
	for _, d := range Registry {
		s[d.Key] = d.Default
	}
	return s
}

// Current returns a copy of the process's latest applied settings.
func Current() Snapshot {
	s := Defaults()
	if v := current.Load(); v != nil {
		for k, x := range v.(Snapshot) {
			s[k] = x
		}
	}
	return s
}

// WithSnapshot freezes effective configuration for a unit of work.
func WithSnapshot(ctx context.Context, s Snapshot) context.Context {
	copy := Snapshot{}
	for k, v := range s {
		copy[k] = v
	}
	if value, ok := copy["downloads.user_agent"]; ok {
		ctx = useragent.WithValue(ctx, fmt.Sprint(value))
	}
	return context.WithValue(ctx, snapshotKey{}, copy)
}

// Job captures configuration once so retries retain the original operational choices.
func Job(ctx context.Context, dbc *db.DatabaseConnection, kind string, id pgtype.UUID) (context.Context, error) {
	values, err := Read(ctx, dbc)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	raw, err = dbc.Queries(ctx).CaptureJobConfiguration(ctx, &db.CaptureJobConfigurationParams{Kind: kind, JobID: id, Snapshot: raw})
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	return WithSnapshot(ctx, values), nil
}

// Value resolves the job snapshot before the process cache. Global ML pause is a
// live control, so jobs captured before a pause cannot keep producing follow-ons.
func Value(ctx context.Context, key string) any {
	if key == "ml.paused" {
		if live := current.Load(); live != nil {
			if value, ok := live.(Snapshot)[key]; ok {
				return value
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(snapshotKey{}).(Snapshot); ok {
			if v, ok := s[key]; ok {
				return v
			}
		}
	}
	return Current()[key]
}

// String returns a string setting.
func String(ctx context.Context, key string) string { return fmt.Sprint(Value(ctx, key)) }

// Bool returns a boolean setting.
func Bool(ctx context.Context, key string) bool {
	v, _ := Value(ctx, key).(bool)
	return v
}

// Int returns an integral numeric setting.
func Int(ctx context.Context, key string) int {
	f, _ := strconv.ParseFloat(String(ctx, key), 64)
	return int(f)
}

// Env replaces an operational environment read while retaining bootstrap behavior before initialization.
func Env(ctx context.Context, name string) string {
	if current.Load() != nil || (ctx != nil && ctx.Value(snapshotKey{}) != nil) {
		for _, d := range Registry {
			if d.Env == name {
				return String(ctx, d.Key)
			}
		}
	}
	return os.Getenv(name)
}

// EnvSource reports whether Env resolves from a loaded runtime snapshot or the
// process environment during bootstrap.
func EnvSource(ctx context.Context, name string) string {
	if current.Load() != nil || (ctx != nil && ctx.Value(snapshotKey{}) != nil) {
		for _, d := range Registry {
			if d.Env == name {
				return "runtime settings"
			}
		}
	}
	return "environment bootstrap"
}

// Validate rejects unknown keys and invalid or unbounded values.
func Validate(key string, value any) error {
	for _, d := range Registry {
		if d.Key != key {
			continue
		}
		switch d.Kind {
		case "boolean":
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s must be boolean", key)
			}
		case "number":
			switch value.(type) {
			case float64, float32, int, int32, int64, json.Number:
			default:
				return fmt.Errorf("%s must be numeric", key)
			}
			if key == LibraryMaxBytes {
				// Above 2^53, converting to float64 can hide a fractional byte or overflow.
				raw, err := json.Marshal(value)
				n, ok := new(big.Rat).SetString(string(raw))
				if err != nil || !ok || !n.IsInt() || !n.Num().IsInt64() || n.Sign() < 0 {
					return fmt.Errorf("%s must be a whole byte count between 0 and %d", key, int64(math.MaxInt64))
				}
				return nil
			}
			f, err := strconv.ParseFloat(fmt.Sprint(value), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < d.Min || f > d.Max {
				return fmt.Errorf("%s must be between %g and %g", key, d.Min, d.Max)
			}
			if !d.Fractional() && f != math.Trunc(f) {
				return fmt.Errorf("%s must be an integer", key)
			}
		case "string":
			s, ok := value.(string)
			if !ok || len(s) > 1024 || strings.ContainsAny(s, "\r\n\x00") {
				return fmt.Errorf("invalid %s", key)
			}
			if len(d.Choices) > 0 {
				found := false
				for _, v := range d.Choices {
					found = found || v == s
				}
				if !found {
					return fmt.Errorf("unsupported %s", key)
				}
			}
			if strings.HasSuffix(key, "model") && key != "clip_judgment.model" && (!strings.HasPrefix(key, "agent.") || key == "agent.model") && strings.TrimSpace(s) == "" {
				return fmt.Errorf("model is required")
			}
		}
		return nil
	}
	return fmt.Errorf("unknown live setting %s", key)
}

// Read returns authoritative saved values over registry defaults.
func Read(ctx context.Context, dbc *db.DatabaseConnection) (Snapshot, error) {
	rows, e := dbc.Queries(ctx).ListRuntimeSettings(ctx)
	if e != nil {
		return nil, e
	}
	s := Defaults()
	for _, r := range rows {
		if _, known := s[r.Key]; !known {
			continue
		}
		if r.Key == LibraryMaxBytes {
			s[r.Key] = LibraryByteLimit(r.Value)
			continue
		}
		var v any
		if e = json.Unmarshal(r.Value, &v); e != nil {
			return nil, e
		}
		if e = Validate(r.Key, v); e != nil {
			return nil, e
		}
		s[r.Key] = v
	}
	return s, nil
}

// Save validates an atomic settings patch and maintains legacy instance settings consumers.
func Save(ctx context.Context, dbc *db.DatabaseConnection, user pgtype.UUID, values Snapshot) error {
	if err := RequireAdmin(ctx, dbc, user); err != nil {
		return err
	}
	for k, v := range values {
		if e := Validate(k, v); e != nil {
			return e
		}
	}
	q, tx, e := dbc.NewWithTX(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	for k, v := range values {
		raw, _ := json.Marshal(v)
		if _, e = q.SaveRuntimeSetting(ctx, &db.SaveRuntimeSettingParams{Key: k, Value: raw, UpdatedBy: user}); e != nil {
			return e
		}
		switch k {
		case "downloads.max_height":
			n, _ := strconv.ParseFloat(fmt.Sprint(v), 64)
			e = q.UpsertMaxDownloadHeight(ctx, int32(n))
		case "exports.storage_bytes":
			f, _ := strconv.ParseFloat(fmt.Sprint(v), 64)
			e = q.UpsertClipExportStorageLimit(ctx, int64(f))
		}
		if e != nil {
			return e
		}
	}
	return tx.Commit(ctx)
}

// RequireAdmin checks current account status for each operational mutation.
func RequireAdmin(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) error {
	user, err := dbc.Queries(ctx).SelectUserByID(ctx, id)
	if err != nil || !user.Enabled || user.Role != "admin" {
		return fmt.Errorf("administrator access required")
	}
	return nil
}

// Start imports owning-service defaults once and refreshes by notification plus reconciliation.
func Start(ctx context.Context, dbc *db.DatabaseConnection, service string) error {
	q := dbc.Queries(ctx)
	existing, err := q.ListRuntimeSettings(ctx)
	if err != nil {
		return err
	}
	saved := map[string]bool{}
	for _, row := range existing {
		saved[row.Key] = true
	}
	for _, d := range Registry {
		if d.Owner != service || saved[d.Key] {
			continue
		}
		v := d.Default
		if raw, ok := os.LookupEnv(d.Env); ok && raw != "" {
			var parseErr error
			switch d.Kind {
			case "boolean":
				v, parseErr = strconv.ParseBool(raw)
			case "number":
				v, parseErr = strconv.ParseFloat(raw, 64)
			default:
				v = raw
			}
			if parseErr != nil {
				return fmt.Errorf("invalid bootstrap value for %s", d.Env)
			}
		}
		if service == "web" {
			if legacy, e := q.GetInstanceSettings(ctx); e == nil {
				switch d.Key {
				case "downloads.max_height":
					v = legacy.MaxDownloadHeight
				case "exports.storage_bytes":
					v = legacy.ClipExportStorageLimitBytes
				}
			}
		}
		if e := Validate(d.Key, v); e != nil {
			return e
		}
		raw, _ := json.Marshal(v)
		if e := q.SeedRuntimeSetting(ctx, &db.SeedRuntimeSettingParams{Key: d.Key, Value: raw}); e != nil {
			return e
		}
	}
	host, _ := os.Hostname()
	var appliedHash string
	reload := func() error {
		s, e := Read(ctx, dbc)
		if e != nil {
			return e
		}
		h := snapshotHash(s)
		if h == "" || h != appliedHash {
			current.Store(s)
			useragent.Configure(fmt.Sprint(s["downloads.user_agent"]))
			appliedHash = h
		}
		// Ack is the consumer liveness heartbeat; skip re-applying unchanged snapshots.
		return q.AckRuntimeSettings(ctx, &db.AckRuntimeSettingsParams{
			Service: service, Snapshot: []byte(h), Hostname: host,
		})
	}
	if e := reload(); e != nil {
		return e
	}
	wake := make(chan struct{}, 1)
	wakeReload := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	go db.RunListenLoop(ctx, dbc, []string{"runtime_settings"}, func(*pgconn.Notification) {
		wakeReload()
	}, wakeReload)
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				if e := dbc.Queries(stopCtx).StopRuntimeSettings(stopCtx, service); e != nil {
					slog.Warn("settings shutdown mark failed", "service", service, "error", e)
				}
				return
			case <-tick.C:
			case <-wake:
			}
			if e := reload(); e != nil {
				slog.Warn("settings refresh failed", "service", service, "error", e)
			}
		}
	}()
	return nil
}

// snapshotHash fingerprints a snapshot as canonical JSON (encoding/json sorts map keys).
func snapshotHash(s Snapshot) string {
	raw, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(raw)
}

// WaitWorker parks surplus worker slots between jobs without cancelling active work.
func WaitWorker(ctx context.Context, key string, index int) bool {
	for index >= Int(ctx, key) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return ctx.Err() == nil
}
