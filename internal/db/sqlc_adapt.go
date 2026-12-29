package db

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"reflect"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Some callers expose only one pgx operation. Check that operation's
// signature at the boundary instead of dispatching methods by name.
type partialDB struct{ handle any }

func (a partialDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q, ok := a.handle.(interface {
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	})
	if !ok {
		return pgconn.CommandTag{}, fmt.Errorf("sqlc: Exec is unavailable")
	}
	return q.Exec(ctx, sql, args...)
}

func (a partialDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q, ok := a.handle.(interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	})
	if !ok {
		return nil, fmt.Errorf("sqlc: Query is unavailable")
	}
	rows, err := q.Query(ctx, sql, args...)
	if err == nil && nilHandle(rows) {
		return nil, fmt.Errorf("sqlc: Query returned nil")
	}
	return rows, err
}

func (a partialDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	q, ok := a.handle.(interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	})
	if !ok {
		return errRow{err: fmt.Errorf("sqlc: QueryRow is unavailable")}
	}
	row := q.QueryRow(ctx, sql, args...)
	if nilHandle(row) {
		return errRow{err: fmt.Errorf("sqlc: QueryRow returned nil")}
	}
	return row
}

func (a partialDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults {
	return errBatch{err: fmt.Errorf("batch is unavailable")}
}

type errBatch struct{ err error }

func (b errBatch) Exec() (pgconn.CommandTag, error) { return pgconn.CommandTag{}, b.err }
func (b errBatch) Query() (pgx.Rows, error)         { return nil, b.err }
func (b errBatch) QueryRow() pgx.Row                { return errRow{err: b.err} }
func (b errBatch) Close() error                     { return b.err }

type errRow struct{ err error }

func (r errRow) Scan(dest ...any) error { return r.err }

// Adapt returns a Queries handle for a pool, transaction, or narrower query interface.
// A nil handle returns a Queries value whose statements fail when used.
func Adapt(q any) *Queries {
	// Check typed nils before accepting a DBTX, including a nil *pgxpool.Pool.
	if nilHandle(q) {
		return New(partialDB{})
	}
	if d, ok := q.(DBTX); ok {
		return New(d)
	}
	return New(partialDB{handle: q})
}

func nilHandle(handle any) bool {
	if handle == nil {
		return true
	}
	v := reflect.ValueOf(handle)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// Assign copies a sqlc result into dest. dest must be a non-nil pointer.
// Numbers convert when they fit. A NULL scanned into a non-pointer returns an error.
func Assign(dest any, src any) error {
	dv := reflect.ValueOf(dest)
	if dv.Kind() != reflect.Pointer || dv.IsNil() {
		return fmt.Errorf("sqlc assign: dest must be a non-nil pointer")
	}
	return setValue(dv.Elem(), src)
}

func setFields(dest any, args []any) error {
	v := reflect.ValueOf(dest)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("sqlc params: dest must be a struct pointer")
	}
	s := v.Elem()
	if s.NumField() != len(args) {
		return fmt.Errorf("sqlc params: got %d args, want %d", len(args), s.NumField())
	}
	for i := range args {
		if err := setValue(s.Field(i), args[i]); err != nil {
			return fmt.Errorf("sqlc arg %d: %w", i+1, err)
		}
	}
	return nil
}

func setValue(dst reflect.Value, src any) error {
	if !dst.IsValid() || !dst.CanSet() {
		return fmt.Errorf("sqlc assign: cannot set value")
	}
	if src == nil {
		dst.Set(reflect.Zero(dst.Type()))
		return nil
	}
	sv := reflect.ValueOf(src)
	for sv.IsValid() && sv.Kind() == reflect.Interface && !sv.IsNil() {
		src = sv.Elem().Interface()
		sv = reflect.ValueOf(src)
	}
	if !sv.IsValid() {
		dst.Set(reflect.Zero(dst.Type()))
		return nil
	}
	if sv.Kind() == reflect.Pointer {
		if sv.IsNil() {
			if nillable(dst.Kind()) {
				dst.Set(reflect.Zero(dst.Type()))
				return nil
			}
			return fmt.Errorf("sqlc assign: null into %s", dst.Type())
		}
		return setValue(dst, sv.Elem().Interface())
	}
	if sv.Type().AssignableTo(dst.Type()) {
		dst.Set(sv)
		return nil
	}
	if err := assignKnown(dst, src); err == nil {
		return nil
	} else if err != errNotKnown {
		return err
	}
	if isInt(sv.Kind()) && (isInt(dst.Kind()) || isUint(dst.Kind()) || dst.Kind() == reflect.Float32 || dst.Kind() == reflect.Float64) {
		return assignNumber(dst, sv)
	}
	if (sv.Kind() == reflect.Float32 || sv.Kind() == reflect.Float64) && (dst.Kind() == reflect.Float32 || dst.Kind() == reflect.Float64 || isInt(dst.Kind()) || isUint(dst.Kind())) {
		return assignNumber(dst, sv)
	}
	if dst.Kind() == reflect.String && sv.Kind() == reflect.Slice && sv.Type().Elem().Kind() == reflect.Uint8 {
		dst.SetString(string(sv.Bytes()))
		return nil
	}
	if dst.Kind() == reflect.Slice && dst.Type().Elem().Kind() == reflect.Uint8 && sv.Kind() == reflect.String {
		b := []byte(sv.String())
		dst.Set(reflect.ValueOf(b).Convert(dst.Type()))
		return nil
	}
	if sv.IsValid() && sv.Kind() == dst.Kind() && sv.Kind() != reflect.Slice && sv.Kind() != reflect.Map && sv.Kind() != reflect.Struct && sv.Type().ConvertibleTo(dst.Type()) {
		dst.Set(sv.Convert(dst.Type()))
		return nil
	}
	if dst.Kind() == reflect.Pointer {
		elem := reflect.New(dst.Type().Elem())
		if err := setValue(elem.Elem(), src); err != nil {
			return err
		}
		dst.Set(elem)
		return nil
	}
	if dst.Kind() == reflect.Slice && sv.Kind() == reflect.Slice {
		if sv.IsNil() {
			dst.Set(reflect.Zero(dst.Type()))
			return nil
		}
		out := reflect.MakeSlice(dst.Type(), sv.Len(), sv.Len())
		for i := 0; i < sv.Len(); i++ {
			if err := setValue(out.Index(i), sv.Index(i).Interface()); err != nil {
				return err
			}
		}
		dst.Set(out)
		return nil
	}
	if dst.CanAddr() {
		if scanner, ok := dst.Addr().Interface().(sql.Scanner); ok {
			if err := scanner.Scan(src); err == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("sqlc assign: %T into %s", src, dst.Type())
}

func nillable(k reflect.Kind) bool {
	switch k {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return true
	default:
		return false
	}
}

func isInt(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return true
	default:
		return false
	}
}

func isUint(k reflect.Kind) bool {
	switch k {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	default:
		return false
	}
}

var errNotKnown = fmt.Errorf("not a known sqlc value")

func assignKnown(dst reflect.Value, src any) error {
	switch v := src.(type) {
	case uuid.UUID:
		if dst.Type() == reflect.TypeOf(pgtype.UUID{}) {
			dst.Set(reflect.ValueOf(pgtype.UUID{Bytes: [16]byte(v), Valid: true}))
			return nil
		}
		if dst.Kind() == reflect.String {
			dst.SetString(v.String())
			return nil
		}
	case [16]byte:
		if dst.Type() == reflect.TypeOf(pgtype.UUID{}) {
			dst.Set(reflect.ValueOf(pgtype.UUID{Bytes: v, Valid: true}))
			return nil
		}
	case pgtype.UUID:
		if dst.Type() == reflect.TypeOf(pgtype.UUID{}) {
			dst.Set(reflect.ValueOf(v))
			return nil
		}
		if !v.Valid {
			return nullInto(dst, "uuid")
		}
		if dst.Type() == reflect.TypeOf(uuid.UUID{}) {
			dst.Set(reflect.ValueOf(uuid.UUID(v.Bytes)))
			return nil
		}
		return setValue(dst, v.String())
	case pgtype.Timestamptz:
		if dst.Type() == reflect.TypeOf(pgtype.Timestamptz{}) {
			dst.Set(reflect.ValueOf(v))
			return nil
		}
		if !v.Valid {
			return nullInto(dst, "time")
		}
		return setValue(dst, v.Time)
	case pgtype.Date:
		if dst.Type() == reflect.TypeOf(pgtype.Date{}) {
			dst.Set(reflect.ValueOf(v))
			return nil
		}
		if !v.Valid {
			return nullInto(dst, "date")
		}
		return setValue(dst, v.Time)
	case pgtype.Text:
		if !v.Valid {
			return nullInto(dst, "text")
		}
		return setValue(dst, v.String)
	case pgtype.Int4:
		if !v.Valid {
			return nullInto(dst, "int4")
		}
		return setValue(dst, v.Int32)
	case pgtype.Int8:
		if !v.Valid {
			return nullInto(dst, "int8")
		}
		return setValue(dst, v.Int64)
	case pgtype.Float8:
		if !v.Valid {
			return nullInto(dst, "float8")
		}
		return setValue(dst, v.Float64)
	case pgtype.Bool:
		if !v.Valid {
			return nullInto(dst, "bool")
		}
		return setValue(dst, v.Bool)
	case pgtype.Numeric:
		if dst.Type() == reflect.TypeOf(pgtype.Numeric{}) {
			dst.Set(reflect.ValueOf(v))
			return nil
		}
		f, err := v.Float64Value()
		if err != nil {
			return err
		}
		if !f.Valid {
			return nullInto(dst, "numeric")
		}
		return setValue(dst, f.Float64)
	default:
		return errNotKnown
	}
	return errNotKnown
}

func nullInto(dst reflect.Value, what string) error {
	if nillable(dst.Kind()) {
		dst.Set(reflect.Zero(dst.Type()))
		return nil
	}
	return fmt.Errorf("sqlc assign: null %s into %s", what, dst.Type())
}

func assignNumber(dst reflect.Value, sv reflect.Value) error {
	switch sv.Kind() {
	case reflect.Float32, reflect.Float64:
		f := sv.Float()
		switch dst.Kind() {
		case reflect.Float32, reflect.Float64:
			if dst.OverflowFloat(f) {
				return fmt.Errorf("sqlc assign: %v overflows %s", f, dst.Type())
			}
			dst.SetFloat(f)
			return nil
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if math.Trunc(f) != f {
				return fmt.Errorf("sqlc assign: %v is not a whole number", f)
			}
			n := int64(f)
			if dst.OverflowInt(n) {
				return fmt.Errorf("sqlc assign: %v overflows %s", f, dst.Type())
			}
			dst.SetInt(n)
			return nil
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if f < 0 || math.Trunc(f) != f {
				return fmt.Errorf("sqlc assign: %v is not a whole unsigned number", f)
			}
			if dst.OverflowUint(uint64(f)) {
				return fmt.Errorf("sqlc assign: %v overflows %s", f, dst.Type())
			}
			dst.SetUint(uint64(f))
			return nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := sv.Int()
		switch dst.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if dst.OverflowInt(n) {
				return fmt.Errorf("sqlc assign: %d overflows %s", n, dst.Type())
			}
			dst.SetInt(n)
			return nil
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if n < 0 || dst.OverflowUint(uint64(n)) {
				return fmt.Errorf("sqlc assign: %d overflows %s", n, dst.Type())
			}
			dst.SetUint(uint64(n))
			return nil
		case reflect.Float32, reflect.Float64:
			dst.SetFloat(float64(n))
			return nil
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n := sv.Uint()
		switch dst.Kind() {
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if dst.OverflowUint(n) {
				return fmt.Errorf("sqlc assign: %d overflows %s", n, dst.Type())
			}
			dst.SetUint(n)
			return nil
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if n > math.MaxInt64 || dst.OverflowInt(int64(n)) {
				return fmt.Errorf("sqlc assign: %d overflows %s", n, dst.Type())
			}
			dst.SetInt(int64(n))
			return nil
		case reflect.Float32, reflect.Float64:
			dst.SetFloat(float64(n))
			return nil
		}
	}
	return fmt.Errorf("sqlc assign: %s into %s", sv.Type(), dst.Type())
}
