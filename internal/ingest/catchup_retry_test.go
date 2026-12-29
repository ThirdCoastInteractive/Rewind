package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCatchupStopsAfterThreeIdenticalFailures(t *testing.T) {
	status := map[string]any{
		"preview":  true,
		"waveform": true,
		"seek":     false,
	}
	const hash = "abc"
	const seekErr = "validate seek sheets for level fine: truncated"
	const asrErr = "whisper failed"
	for i := 0; i < 2; i++ {
		noteAssetFailure(status, "seek", seekErr, hash)
		noteAssetFailure(status, "transcribe", asrErr, hash)
	}
	if assetKindCapped(status, "seek", hash) || assetKindCapped(status, "transcribe", hash) {
		t.Fatal("two identical failures capped the kind")
	}
	noteAssetFailure(status, "seek", seekErr, hash)
	noteAssetFailure(status, "transcribe", asrErr, hash)
	if !assetKindCapped(status, "seek", hash) || !assetKindCapped(status, "transcribe", hash) {
		t.Fatal("three identical failures were not capped")
	}

	id := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	q := db.New(nil)
	enqueueCatchupAssetsGuarded(context.Background(), q, id, status, hash, nil)
	enqueued, err := enqueueCatchupTranscribe(context.Background(), q, id, status, hash, nil)
	if err != nil || enqueued {
		t.Fatalf("capped catchup enqueued transcribe=%v err=%v", enqueued, err)
	}
	if assetKindCapped(status, "seek", "other-hash") || assetKindCapped(status, "transcribe", "other-hash") {
		t.Fatal("file hash change did not clear the cap")
	}

	fresh := map[string]any{}
	noteAssetFailure(fresh, "seek", "one", hash)
	noteAssetFailure(fresh, "seek", "one", hash)
	noteAssetFailure(fresh, "seek", "two", hash)
	if assetKindCapped(fresh, "seek", hash) {
		t.Fatal("a different error kept the previous count")
	}

	rejected := map[string]any{"preview": true, "waveform": true, "seek": false}
	forceAssetCap(rejected, "seek", "verifier rejected seek: fine", hash)
	if !assetKindCapped(rejected, "seek", hash) {
		t.Fatal("verifier rejection did not cap seek")
	}
	enqueueCatchupAssetsGuarded(context.Background(), q, id, rejected, hash, nil)
}

func TestCatchupHoldAllSkipsAssetsTranscribeAnalysis(t *testing.T) {
	raw := []byte(`{"kinds":["all"]}`)
	for _, kind := range []string{HoldAssets, HoldTranscribe, "analysis"} {
		if !Held(raw, kind) {
			t.Fatalf("Held(all) %s = false", kind)
		}
		if !catchupHeld(raw, kind) {
			t.Fatalf("catchup guard %s = false", kind)
		}
	}
	status := map[string]any{"preview": false, "waveform": false, "seek": false}
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	q := db.New(nil)
	enqueueCatchupAssetsGuarded(context.Background(), q, id, status, "hash", raw)
	enqueued, err := enqueueCatchupTranscribe(context.Background(), q, id, status, "hash", raw)
	if err != nil || enqueued {
		t.Fatalf("held transcribe enqueued=%v err=%v", enqueued, err)
	}
	if !catchupSkipsAnalysis(raw) {
		t.Fatal("held analysis was not skipped")
	}
}

func TestAutomationHoldMissingColumnIsNotHeld(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	raw := readAutomationHold(context.Background(), fakeHoldQuery{
		row: fakeHoldRow{err: &pgconn.PgError{Code: "42703", Message: `column "automation_hold" does not exist`}},
	}, id)
	if raw != nil || Held(raw, HoldAssets) || catchupHeld(raw, HoldTranscribe) || catchupHeld(raw, "analysis") {
		t.Fatalf("missing column hold=%q", raw)
	}
	if !automationHoldMissingColumn(&pgconn.PgError{Code: "42703"}) {
		t.Fatal("42703 was not recognized")
	}
	if automationHoldMissingColumn(&pgconn.PgError{Code: "42P01"}) {
		t.Fatal("undefined table is not a missing column")
	}
}

type fakeHoldQuery struct {
	row fakeHoldRow
}

func (f fakeHoldQuery) QueryRow(context.Context, string, ...any) pgx.Row {
	return f.row
}

type fakeHoldRow struct {
	raw []byte
	err error
}

func (f fakeHoldRow) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	if len(dest) == 0 {
		return nil
	}
	target, ok := dest[0].(*[]byte)
	if !ok {
		return nil
	}
	*target = append([]byte(nil), f.raw...)
	return nil
}
