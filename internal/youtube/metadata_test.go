package youtube

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestUploadRejectsMissingMetadataBeforeNetwork(t *testing.T) {
	for _, tc := range []struct {
		name, title, description string
		tags                     []string
		missing                  string
	}{
		{"title", " \t", "A description", []string{"show"}, "title"},
		{"description", "Title", "\n \t", []string{"show"}, "description"},
		{"nil tags", "Title", "A description", nil, "tags"},
		{"empty tags", "Title", "A description", []string{}, "tags"},
		{"blank tags", "Title", "A description", []string{"", " \n"}, "tags"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer srv.Close()
			client := Client{HTTP: srv.Client(), TokenURL: srv.URL, UploadURL: srv.URL}
			_, err := client.Upload(t.Context(), Account{ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh"}, Request{
				Title: tc.title, Description: tc.description, Tags: tc.tags, FilePath: "missing.mp4",
			})
			if err == nil || !strings.Contains(err.Error(), tc.missing) || !strings.Contains(err.Error(), "upload blocked") {
				t.Fatalf("expected actionable metadata refusal, got %v", err)
			}
			if requests != 0 {
				t.Fatalf("made %d network requests for incomplete metadata", requests)
			}
		})
	}
}

func TestPublishRejectsMissingMetadataBeforeClaim(t *testing.T) {
	// An unconnected Queries would panic if validation reached the upload claim.
	export := Export{Kind: "clip", ID: pgtype.UUID{Valid: true}, Title: "Saved title"}
	_, err := publish(t.Context(), &db.Queries{}, Client{}, export, "", " ", nil, "private", "", pgtype.UUID{}, "", "", false)
	if err == nil || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), "tags") {
		t.Fatalf("expected missing description and tags before claiming, got %v", err)
	}
	_, err = Publish(WithReuploadConfirm(t.Context()), &db.DatabaseConnection{}, Client{}, export, "", " ", nil, "private", "", pgtype.UUID{}, "", "", false)
	if err == nil || !strings.Contains(err.Error(), "upload blocked") {
		t.Fatalf("reupload bypassed metadata validation: %v", err)
	}
}

func TestScheduledUploadUsesSavedDescription(t *testing.T) {
	pack := &db.GetStitchYouTubePackagingRow{
		Title: "Saved title", Description: "Saved description", Tags: []string{"", " show "},
		YoutubeChapters: []byte(`[{"title":"Opening","start_seconds":0},{"title":"Discussion","start_seconds":60}]`),
	}
	got, err := scheduledUploadDescription(pack)
	if err != nil || got != "Saved description\n\n0:00 Opening\n1:00 Discussion" {
		t.Fatalf("saved description and chapters = %q, %v", got, err)
	}
	pack.Description = " "
	if _, err := scheduledUploadDescription(pack); err == nil || !strings.Contains(err.Error(), "description") {
		t.Fatalf("generated chapters bypassed required description: %v", err)
	}
	pack.Description = "Saved description"
	pack.Tags = []string{" "}
	if _, err := scheduledUploadDescription(pack); err == nil || !strings.Contains(err.Error(), "tags") {
		t.Fatalf("scheduled upload accepted blank tags: %v", err)
	}
}
