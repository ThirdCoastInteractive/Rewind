package transcription

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestInsertAlignWordsRequiresDatabase(t *testing.T) {
	id, err := InsertAlignWords(context.Background(), nil, pgtype.UUID{}, nil, nil)
	if id != "" || err == nil || err.Error() != "database unavailable" {
		t.Fatalf("job %q, error %v", id, err)
	}
}
