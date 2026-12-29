package db

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func set(t *testing.T, dest any, src any) {
	t.Helper()
	dv := reflect.ValueOf(dest)
	if err := setValue(dv.Elem(), src); err != nil {
		t.Fatal(err)
	}
}

func TestSetValueConversions(t *testing.T) {
	id := uuid.MustParse("40000000-0000-4000-8000-000000000001")
	var got pgtype.UUID
	set(t, &got, id.String())
	if !got.Valid || uuid.UUID(got.Bytes) != id {
		t.Fatalf("uuid string: %+v", got)
	}
	var got2 pgtype.UUID
	set(t, &got2, id)
	if uuid.UUID(got2.Bytes) != id {
		t.Fatalf("uuid value: %+v", got2)
	}

	var n int32
	set(t, &n, 7)
	if n != 7 {
		t.Fatalf("int32 %d", n)
	}
	dv := reflect.ValueOf(&n).Elem()
	if err := setValue(dv, int64(1<<31)); err == nil {
		t.Fatal("expected overflow")
	}

	var s string
	sp := "title"
	set(t, &s, &sp)
	if s != "title" {
		t.Fatal(s)
	}
	var ps *string
	set(t, &ps, "x")
	if ps == nil || *ps != "x" {
		t.Fatalf("ptr %v", ps)
	}

	var ids []pgtype.UUID
	set(t, &ids, []string{id.String()})
	if len(ids) != 1 || uuid.UUID(ids[0].Bytes) != id {
		t.Fatalf("slice %+v", ids)
	}

	var text string
	if err := Assign(&text, any("show")); err != nil {
		t.Fatal(err)
	}
	if text != "show" {
		t.Fatal(text)
	}
	var wide int
	if err := Assign(&wide, int32(4)); err != nil {
		t.Fatal(err)
	}
	if wide != 4 {
		t.Fatal(wide)
	}
	var when time.Time
	stamp := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	if err := Assign(&when, pgtype.Timestamptz{Time: stamp, Valid: true}); err != nil {
		t.Fatal(err)
	}
	if !when.Equal(stamp) {
		t.Fatal(when)
	}
	var asString string
	if err := Assign(&asString, pgtype.UUID{Bytes: [16]byte(id), Valid: true}); err != nil {
		t.Fatal(err)
	}
	if asString != id.String() {
		t.Fatal(asString)
	}

	var params StoreLoadProjectStyleParams
	if err := setFields(&params, []any{id.String(), id}); err != nil {
		t.Fatal(err)
	}
	if !params.Column1.Valid || !params.Column2.Valid {
		t.Fatalf("%+v", params)
	}
}
