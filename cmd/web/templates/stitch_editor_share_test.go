package templates

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func TestStitchSettingsShareOutletStaysOutsideTheSettingsForm(t *testing.T) {
	raw, err := os.ReadFile("stitch_editor_settings.templ")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	form := strings.Index(text, `id="stitch-settings-form"`)
	share := strings.Index(text, `id="stitch-share"`)
	if form < 0 || share < 0 || share < form {
		t.Fatal("share outlet missing or placed before the settings form")
	}
	closeForm := strings.LastIndex(text[:share], "</form>")
	if closeForm < form {
		t.Fatal("share outlet is inside the settings form")
	}
	settingsForm := text[form:closeForm]
	if strings.Contains(settingsForm, `name="username"`) || strings.Contains(settingsForm, "stitch-share") {
		t.Fatal("share fields must not be settings form fields")
	}
	if !strings.Contains(text, `data-on:toggle={ stitchShareToggleAction(projectID) }`) {
		t.Fatal("share block must load when it opens")
	}
	if strings.Contains(text, "window.confirm") {
		t.Fatal("share must not use window.confirm")
	}
	outlet := text[share:]
	if strings.Contains(outlet, `name="username"`) || strings.Contains(outlet, "<form") {
		t.Fatal("first settings paint must leave #stitch-share empty")
	}
}

func TestStitchShareToggleAndPostDropSettingsSignals(t *testing.T) {
	load := stitchShareToggleAction("project-1")
	add := stitchSharePostAction("project-1", "stitch-share-add", "share")
	remove := stitchSharePostAction("project-1", "stitch-share-remove-0", "unshare")
	for _, action := range []string{load, add, remove} {
		if !strings.Contains(action, "filterSignals:{include:/^$/}") {
			t.Fatalf("action sends signals: %s", action)
		}
		if strings.Contains(action, "window.confirm") || strings.Contains(action, "stitch-settings-form") {
			t.Fatalf("action is tied to the settings form: %s", action)
		}
	}
	if !strings.Contains(load, "if (el.open)") || !strings.Contains(load, `@get("/api/stitch/projects/project-1/share"`) {
		t.Fatalf("load action = %s", load)
	}
	if !strings.Contains(add, `@post("/api/stitch/projects/project-1/share"`) || !strings.Contains(add, `selector:"#stitch-share-add"`) {
		t.Fatalf("add action = %s", add)
	}
	if !strings.Contains(remove, `@post("/api/stitch/projects/project-1/unshare"`) {
		t.Fatalf("remove action = %s", remove)
	}
}

func TestStitchShareFragmentShowsOwnerEditorsAndOwnerControls(t *testing.T) {
	var output bytes.Buffer
	view := StitchShareView{ProjectID: "project-1", Owner: "ada", Editors: []string{"bea<script>"}, CanManage: true, Loaded: true}
	if err := StitchShareFragment(view).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	for _, want := range []string{
		`id="stitch-share"`,
		"ada",
		"Editors can open and export this project. They cannot delete it or change the owner.",
		"bea&lt;script&gt;",
		`id="stitch-share-add"`,
		`name="username"`,
		`id="stitch-share-remove-0"`,
		"Remove",
		"filterSignals:{include:/^$/}",
		"/api/stitch/projects/project-1/share",
		"/api/stitch/projects/project-1/unshare",
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(markup, "<script>") || strings.Contains(markup, "window.confirm") || strings.Contains(markup, "Delete project") || strings.Contains(markup, `name="owner"`) {
		t.Fatalf("share fragment includes a forbidden control: %s", markup)
	}
}

func TestStitchShareFragmentHidesManagementForEditors(t *testing.T) {
	var output bytes.Buffer
	view := StitchShareView{ProjectID: "project-1", Owner: "ada", Editors: []string{"bea"}, CanManage: false, Loaded: true}
	if err := StitchShareFragment(view).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if strings.Contains(markup, "stitch-share-add") || strings.Contains(markup, "Remove") || strings.Contains(markup, "<form") {
		t.Fatalf("editor view must not grant or revoke: %s", markup)
	}
	if !strings.Contains(markup, "ada") || !strings.Contains(markup, "bea") {
		t.Fatalf("editor view dropped the access list: %s", markup)
	}
}

func TestStitchShareFragmentAccessErrorStaysEmpty(t *testing.T) {
	var output bytes.Buffer
	view := StitchShareView{ProjectID: "project-1", Error: "You do not have access to sharing for this project."}
	if err := StitchShareFragment(view).Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	markup := output.String()
	if !strings.Contains(markup, `role="alert"`) || strings.Contains(markup, "stitch-share-add") || strings.Contains(markup, "No editors") {
		t.Fatalf("access error markup = %s", markup)
	}
}
