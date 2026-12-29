package clipready

import (
	"context"
	"fmt"
	"reflect"
	"time"
	"unsafe"

	"github.com/jackc/pgx/v5/pgconn"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

type videoCreatedExec interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// BackfillVideoCreated inserts one video.created row for each video that has a
// media path, whose created_at (the archive time) is at or after since, and
// that has no video.created event yet. Optional payload keys are omitted when
// absent. A second call inserts nothing. The event's created_at is the insert time.
func BackfillVideoCreated(ctx context.Context, dbh any, since time.Time) (int, error) {
	exec, err := videoCreatedExecFrom(dbh)
	if err != nil {
		return 0, err
	}
	tag, err := sqlcQueries(exec).BackfillVideoCreatedArgs(ctx, since)
	if err != nil {
		return 0, fmt.Errorf("video.created backfill: %w", err)
	}
	n := tag
	if n < 0 {
		return 0, nil
	}
	return int(n), nil
}

func videoCreatedExecFrom(dbh any) (videoCreatedExec, error) {
	if dbh == nil {
		return nil, fmt.Errorf("video.created backfill: database is required")
	}
	switch v := dbh.(type) {
	case *db.Queries:
		raw := queriesDB(v)
		if raw == nil {
			return nil, fmt.Errorf("video.created backfill: database is required")
		}
		exec, ok := raw.(videoCreatedExec)
		if !ok {
			return nil, fmt.Errorf("video.created backfill: database is required")
		}
		return exec, nil
	case videoCreatedExec:
		if isNilValue(v) {
			return nil, fmt.Errorf("video.created backfill: database is required")
		}
		return v, nil
	default:
		return nil, fmt.Errorf("video.created backfill: database is required")
	}
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// queriesDB reads the connection sqlc stores on Queries. That field is
// unexported, and the lookup has to run on the same connection as the caller.
func queriesDB(q *db.Queries) db.DBTX {
	if q == nil {
		return nil
	}
	type layout struct {
		DB db.DBTX
	}
	return (*layout)(unsafe.Pointer(q)).DB
}
