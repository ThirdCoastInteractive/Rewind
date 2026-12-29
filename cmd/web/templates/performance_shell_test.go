package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestStitchLibraryShellKeepsControlsWhileRowsLoad(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	view := StitchLibraryView{ViewerID: owner, FilterUser: owner, FilterUserName: "Preview", CanManage: true}
	var out bytes.Buffer
	if err := StitchLibraryShell("/stitch?results=1", "Preview", view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	results := strings.Index(html, `id="stitch-library-results"`)
	toolbar := strings.Index(html, `data-stitch-library-search`)
	if results < 0 || toolbar < results {
		t.Fatal("initial search toolbar is not inside the replaceable results region")
	}
	if strings.Count(html, `id="stitch-new-project"`) != 1 {
		t.Fatal("initial shell should render exactly one New Project form")
	}
	if !strings.Contains(html, "Loading projects…") {
		t.Fatal("initial shell should announce that projects are loading")
	}
}

func TestNetworkShellDefersCoreGraphAndHasIndependentCommenterRequest(t *testing.T) {
	var out bytes.Buffer
	if err := Network(nil, nil, "", false, "Preview", nil, nil, nil, nil, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `data-network-deferred="true"`) {
		t.Fatal("empty network shell should trigger core graph loading after render")
	}
	if !strings.Contains(html, `networkDatastarReady`) {
		t.Fatal("deferred core request should wait for DataStar initialization")
	}
	if !strings.Contains(html, `id="network-commenter-loader"`) || !strings.Contains(html, `data-on:network-commenter-refresh`) {
		t.Fatal("commenter query should have its own retryable DataStar request element")
	}
}

func TestDeferredNetworkCommenterPayloadKeepsChannelEdge(t *testing.T) {
	const commenterID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	const channelID = "channel-42"
	raw := networkCommenterGraphJSON(
		[]NetworkCommenter{{ID: commenterID, DisplayName: "Commenter"}},
		[]NetworkCommenterEdge{{ID: "edge-42", FromChannelID: channelID, CommenterID: commenterID, Kind: "commented_by", Weight: 3}},
	)
	var graph networkGraph
	if err := json.Unmarshal([]byte(raw), &graph); err != nil {
		t.Fatal(err)
	}
	if len(graph.Links) != 1 || graph.Links[0].Source != channelID || graph.Links[0].Target != "commenter:"+commenterID {
		t.Fatalf("deferred commenter links = %+v", graph.Links)
	}
	if len(graph.Nodes) != 2 {
		t.Fatalf("expected channel placeholder and commenter only, got %d nodes", len(graph.Nodes))
	}
}
