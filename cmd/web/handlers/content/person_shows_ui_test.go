package content

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/voicecampaign"
)

func TestPersonShowInlineFormsAndEmptyMatchScope(t *testing.T) {
	var b bytes.Buffer
	view := templates.PersonHub{Person: templates.PersonDirectory{ID: "ben", Name: "Ben Avery"}, ShowOptions: []templates.AppearanceShow{{ID: "the-show", Name: "The Show"}, {ID: "lemon", Name: "Lemon Party"}}}
	if err := templates.PersonShowEditor(view).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{`id="person-shows"`, `method="POST" action="/people/ben/shows"`, `name="show_id"`, `name="new_show_name"`, `The Show`, `Lemon Party`, `value="guest" selected`, `value="co-host"`, `Create and link`, `more than one show`} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing inline show affordance %s", want)
		}
	}
	if strings.Count(html, `method="POST" action="/people/ben/shows"`) != 2 || strings.Contains(html, `formaction=`) || strings.Contains(html, `formmethod=`) {
		t.Fatal("show mutations must use separate actual POST forms")
	}
	b.Reset()
	if err := templates.PeopleAppearanceFinder(templates.AppearanceFinder{PersonID: "ben", Shows: []templates.AppearanceShow{{ID: "the-show", Name: "The Show"}}, SelectedShowID: "the-show", ScanExisting: true, Previewed: true, MaxVideos: 20, ReturnURL: "/people/ben"}).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `No archived episodes linked to this show are available to match.`) || !strings.Contains(b.String(), `Assign episodes to this show on their video pages.`) || !strings.Contains(b.String(), `disabled>Start matching`) {
		t.Fatalf("empty scope was not explained: %s", b.String())
	}
}

func TestPersonShowCampaignScope(t *testing.T) {
	showwide := voicecampaign.Status{ShowID: "kino"}
	if appearanceCampaignApplies(showwide, "ben", nil) {
		t.Fatal("unlinked person inherited unrelated show-wide rule")
	}
	shows := []templates.AppearanceShow{{ID: "kino", Name: "Kino Casino"}}
	if !appearanceCampaignApplies(showwide, "ppp", shows) || !appearanceCampaignApplies(showwide, "", nil) {
		t.Fatal("linked show-wide or main People rule hidden")
	}
	if !appearanceCampaignApplies(voicecampaign.Status{PersonID: "ben", ShowID: "the-show"}, "ben", nil) {
		t.Fatal("own person-specific rule hidden")
	}
	if appearanceCampaignApplies(voicecampaign.Status{PersonID: "ppp", ShowID: "kino"}, "ben", shows) {
		t.Fatal("another person's rule shown")
	}
}
