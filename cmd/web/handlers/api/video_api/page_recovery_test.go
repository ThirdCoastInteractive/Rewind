package video_api

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
)

func TestEmptyVideoPageRecoveryIsBounded(t *testing.T) {
	for _, totalPages := range []int{1, 7} {
		var calls []int
		fetch := func(page int) ([]*db.ListVideosPaginatedRow, components.Pagination, error) {
			calls = append(calls, page)
			return []*db.ListVideosPaginatedRow{{}}, components.Pagination{CurrentPage: page, TotalPages: totalPages}, nil
		}
		_, got, err := recoverEmptyVideoPage(100000, nil, components.Pagination{}, fetch)
		if err != nil {
			t.Fatal(err)
		}
		want := []int{1}
		if totalPages > 1 {
			want = append(want, totalPages)
		}
		if !reflect.DeepEqual(calls, want) || got.CurrentPage != totalPages {
			t.Fatalf("pages=%d calls=%v pagination=%+v", totalPages, calls, got)
		}
	}
}

func TestEmptyVideoLibraryDoesNotRetryEveryPage(t *testing.T) {
	calls := 0
	rows, pagination, err := recoverEmptyVideoPage(100000, nil, components.Pagination{}, func(page int) ([]*db.ListVideosPaginatedRow, components.Pagination, error) {
		calls++
		return nil, components.Pagination{CurrentPage: 1, TotalPages: 1}, nil
	})
	if err != nil || calls != 1 || len(rows) != 0 || pagination.CurrentPage != 1 {
		t.Fatalf("calls=%d rows=%d pagination=%+v err=%v", calls, len(rows), pagination, err)
	}
}

func TestRecoverEmptyVideoPageReturnsFetchError(t *testing.T) {
	_, _, err := recoverEmptyVideoPage(4, nil, components.Pagination{}, func(int) ([]*db.ListVideosPaginatedRow, components.Pagination, error) {
		return nil, components.Pagination{}, errors.New("list videos: database unavailable")
	})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("fetch error: %v", err)
	}
}
