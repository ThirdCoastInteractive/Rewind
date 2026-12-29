package youtube

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadUploadStatesChecksOwnershipAndBatches(t *testing.T) {
	var ids []string
	for i := 0; i < 51; i++ {
		ids = append(ids, fmt.Sprintf("v%d", i))
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			fmt.Fprint(w, `{"access_token":"access"}`)
		case "/channels":
			fmt.Fprint(w, `{"items":[{"id":"mine"}]}`)
		case "/videos":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer access" {
				t.Error("missing authorization")
			}
			batch := strings.Split(r.URL.Query().Get("id"), ",")
			if len(batch) > 50 {
				t.Error("batch too large")
			}
			calls++
			fmt.Fprintf(w, `{"items":[{"id":"%s","snippet":{"channelId":"mine"},"status":{"uploadStatus":"processed","privacyStatus":"public"},"processingDetails":{"processingStatus":"succeeded"},"fileDetails":{"fileSize":"12"}},{"id":"v2","snippet":{"channelId":"foreign"}},{"id":"unrequested","snippet":{"channelId":"mine"}}]}`, batch[0])
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL}
	got, err := client.ReadUploadStates(context.Background(), testAccount(), ids)
	if err != nil || calls != 2 || len(got) != 2 || got["v0"].FileDetails.FileSize != "12" || got["v50"].ProcessingDetails.ProcessingStatus != "succeeded" {
		t.Fatalf("got %+v %v", got, err)
	}
}
