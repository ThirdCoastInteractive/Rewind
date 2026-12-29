package video_api

import "testing"

func TestPaginationForEmptyPage(t *testing.T) {
	p := paginationFor(nil, 3, 48)
	if p.TotalItems != 0 || p.TotalPages != 1 || p.HasNext || p.HasPrev {
		t.Fatalf("pagination = %+v", p)
	}
	if p.CurrentPage != 1 {
		t.Fatalf("current = %d", p.CurrentPage)
	}
}
