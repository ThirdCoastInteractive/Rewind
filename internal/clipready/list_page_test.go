package clipready

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestListNewVideosPaging(t *testing.T) {
	if got := normalizeNewVideoLimit(0); got != 50 {
		t.Fatalf("default limit %d", got)
	}
	if got := normalizeNewVideoLimit(-3); got != 50 {
		t.Fatalf("negative limit %d", got)
	}
	if got := normalizeNewVideoLimit(500); got != 500 {
		t.Fatalf("max limit %d", got)
	}
	if got := normalizeNewVideoLimit(501); got != 500 {
		t.Fatalf("over max %d", got)
	}

	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := []newVideoRow{
		{ID: pagingVideoID(1000), CreatedAt: since},
		{ID: pagingVideoID(1001), CreatedAt: since.Add(-time.Hour)},
	}
	for i := 1; i <= 120; i++ {
		rows = append(rows, newVideoRow{
			ID:        pagingVideoID(i),
			CreatedAt: since.Add(time.Duration(i) * time.Second),
		})
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}

	seen := map[string]struct{}{}
	cursor := ""
	var sizes []int
	for {
		ids, next, total, err := pageNewVideoIDs(rows, since, "", cursor, 0)
		if err != nil {
			t.Fatal(err)
		}
		if total != 120 {
			t.Fatalf("total %d", total)
		}
		if len(ids) == 0 {
			t.Fatal("empty page")
		}
		for _, id := range ids {
			if _, ok := seen[id]; ok {
				t.Fatalf("duplicate %s", id)
			}
			seen[id] = struct{}{}
		}
		sizes = append(sizes, len(ids))
		if next == "" {
			break
		}
		if len(sizes) > 5 {
			t.Fatal("did not finish")
		}
		cursor = next
	}
	if len(seen) != 120 {
		t.Fatalf("got %d ids", len(seen))
	}
	if len(sizes) != 3 || sizes[0] != 50 || sizes[1] != 50 || sizes[2] != 20 {
		t.Fatalf("pages %v", sizes)
	}
	if _, ok := seen[pagingVideoID(1000)]; ok {
		t.Fatal("row at since was included")
	}
	if _, ok := seen[pagingVideoID(1001)]; ok {
		t.Fatal("row before since was included")
	}

	ids, next, total, err := pageNewVideoIDs(rows, since, "", "", 500)
	if err != nil {
		t.Fatal(err)
	}
	if total != 120 || len(ids) != 120 || next != "" {
		t.Fatalf("full page len=%d next=%q total=%d", len(ids), next, total)
	}
	ids, next, total, err = pageNewVideoIDs(rows, since, "", "", 501)
	if err != nil {
		t.Fatal(err)
	}
	if total != 120 || len(ids) != 120 || next != "" {
		t.Fatalf("clamped page len=%d next=%q total=%d", len(ids), next, total)
	}

	first, firstCursor, _, err := pageNewVideoIDs(rows, since, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	second, _, secondTotal, err := pageNewVideoIDs(rows, since, "", firstCursor, 50)
	if err != nil {
		t.Fatal(err)
	}
	if secondTotal != 120 || len(second) != 50 {
		t.Fatalf("second page %d total %d", len(second), secondTotal)
	}
	cTime, cID, err := decodeNewVideoCursor(firstCursor)
	if err != nil {
		t.Fatal(err)
	}
	if cID != first[len(first)-1] {
		t.Fatalf("cursor id %s last %s", cID, first[len(first)-1])
	}
	aliased, _, aliasTotal, err := pageNewVideoIDs(rows, since, cID, firstCursor, 50)
	if err != nil {
		t.Fatal(err)
	}
	if aliasTotal != 120 || strings.Join(aliased, ",") != strings.Join(second, ",") {
		t.Fatal("cursor is not an alias of after_id")
	}
	if _, _, _, err = pageNewVideoIDs(rows, since, pagingVideoID(1), firstCursor, 50); err == nil || !strings.Contains(err.Error(), "invalid cursor") {
		t.Fatalf("mismatched after_id: %v", err)
	}
	continued, _, continuedTotal, err := pageNewVideoIDs(rows, cTime, cID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(continued, ",") != strings.Join(second, ",") {
		t.Fatal("after_id keyset did not match cursor")
	}
	if continuedTotal != 70 {
		t.Fatalf("after_id total %d", continuedTotal)
	}

	early, err := encodeNewVideoCursor(since.Add(-time.Hour), pagingVideoID(1))
	if err != nil {
		t.Fatal(err)
	}
	fromEarly, _, earlyTotal, err := pageNewVideoIDs(rows, since, "", early, 50)
	if err != nil {
		t.Fatal(err)
	}
	if earlyTotal != 120 || strings.Join(fromEarly, ",") != strings.Join(first, ",") {
		t.Fatal("cursor before since dropped the since filter")
	}

	if _, _, _, err = pageNewVideoIDs(rows, since, "", "%%%", 50); err == nil || !strings.Contains(err.Error(), "invalid cursor") {
		t.Fatalf("garbage cursor: %v", err)
	}
	bad := base64.StdEncoding.EncodeToString([]byte("nope"))
	if _, _, _, err = pageNewVideoIDs(rows, since, "", bad, 50); err == nil || !strings.Contains(err.Error(), "invalid cursor") {
		t.Fatalf("bad payload: %v", err)
	}
	if _, _, _, err = pageNewVideoIDs(rows, since, "not-a-uuid", "", 50); err == nil || !strings.Contains(err.Error(), "invalid after_id") {
		t.Fatalf("bad after_id: %v", err)
	}
}

func TestListNewVideosSameTimestamp(t *testing.T) {
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	idA := pagingVideoID(1)
	idB := pagingVideoID(2)
	rows := []newVideoRow{{ID: idB, CreatedAt: at}, {ID: idA, CreatedAt: at}}
	since := at.Add(-time.Second)
	ids, next, total, err := pageNewVideoIDs(rows, since, "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(ids) != 1 || ids[0] != idA || next == "" {
		t.Fatalf("first %+v next %q total %d", ids, next, total)
	}
	cTime, cID, err := decodeNewVideoCursor(next)
	if err != nil {
		t.Fatal(err)
	}
	ids, next, total, err = pageNewVideoIDs(rows, since, "", next, 1)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(ids) != 1 || ids[0] != idB || next != "" {
		t.Fatalf("second %+v next %q total %d", ids, next, total)
	}
	ids, _, _, err = pageNewVideoIDs(rows, cTime, cID, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != idB {
		t.Fatalf("after_id %+v", ids)
	}
}

func TestListNewVideosPagingKeepsFilters(t *testing.T) {
	sql := mustNamedQuery(t, "CountVideosIngestedSince")
	if !strings.Contains(sql, "v.created_at > $1") {
		t.Fatal("since filter dropped")
	}
	if !strings.Contains(sql, "v.media <> 'metadata'") {
		t.Fatal("media filter dropped")
	}
	if !strings.Contains(sql, "evs.show_creator_id=$2::uuid") || !strings.Contains(sql, "evs.show_creator_id=$3::uuid") {
		t.Fatalf("creator or show filter dropped:\n%s", sql)
	}
	src := string(readTestFile(t, "store.go"))
	start := strings.Index(src, "func ListNewVideosPaged")
	end := strings.Index(src, "func countVideosIngestedSince(")
	if start < 0 || end < start {
		t.Fatal("ListNewVideosPaged missing")
	}
	body := src[start:end]
	if !strings.Contains(body, "CreatorID:") || !strings.Contains(body, "ShowCreatorID:") {
		t.Fatal("creator or show not passed to the list query")
	}
}

func pagingVideoID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}
