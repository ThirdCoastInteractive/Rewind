package templates

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"
)

// StitchShareView is the owner and editor list painted into #stitch-share.
type StitchShareView struct {
	ProjectID string
	Owner     string
	Editors   []string
	CanManage bool
	Loaded    bool
	Error     string
}

// StitchShareFragment renders the share block. Owners can add and remove editors.
// Other viewers who may list access see the same people without those controls.
func StitchShareFragment(view StitchShareView) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var b strings.Builder
		b.WriteString(`<div id="stitch-share" aria-live="polite">`)
		if view.Error != "" {
			b.WriteString(`<p class="stitch-error" role="alert">`)
			b.WriteString(templ.EscapeString(view.Error))
			b.WriteString(`</p>`)
		}
		if view.Loaded {
			b.WriteString(`<p><span class="stitch-muted">Owner</span> <strong>`)
			b.WriteString(templ.EscapeString(view.Owner))
			b.WriteString(`</strong></p>`)
			b.WriteString(`<p class="stitch-muted">Editors can open and export this project. They cannot delete it or change the owner.</p>`)
			b.WriteString(`<p class="stitch-muted">Editors</p>`)
			if len(view.Editors) == 0 {
				b.WriteString(`<p class="stitch-muted">No editors.</p>`)
			} else {
				b.WriteString(`<ul>`)
				for i, name := range view.Editors {
					b.WriteString(`<li><span>`)
					b.WriteString(templ.EscapeString(name))
					b.WriteString(`</span>`)
					if view.CanManage {
						formID := fmt.Sprintf("stitch-share-remove-%d", i)
						b.WriteString(`<form id="`)
						b.WriteString(formID)
						b.WriteString(`" method="post" action="`)
						b.WriteString(templ.EscapeString(stitchSharePath(view.ProjectID, "unshare")))
						b.WriteString(`" data-on:submit__prevent="`)
						b.WriteString(templ.EscapeString(stitchSharePostAction(view.ProjectID, formID, "unshare")))
						b.WriteString(`"><input type="hidden" name="username" value="`)
						b.WriteString(templ.EscapeString(name))
						b.WriteString(`"><button type="submit" class="stitch-button">Remove</button></form>`)
					}
					b.WriteString(`</li>`)
				}
				b.WriteString(`</ul>`)
			}
			if view.CanManage {
				b.WriteString(`<form id="stitch-share-add" method="post" action="`)
				b.WriteString(templ.EscapeString(stitchSharePath(view.ProjectID, "share")))
				b.WriteString(`" data-on:submit__prevent="`)
				b.WriteString(templ.EscapeString(stitchSharePostAction(view.ProjectID, "stitch-share-add", "share")))
				b.WriteString(`"><label>Username<input name="username" autocomplete="off" required maxlength="80"></label><button type="submit" class="stitch-button">Add editor</button></form>`)
			}
		}
		b.WriteString(`</div>`)
		_, err := io.WriteString(w, b.String())
		return err
	})
}

func stitchSharePath(projectID, action string) string {
	return "/api/stitch/projects/" + url.PathEscape(projectID) + "/" + action
}

func stitchShareToggleAction(projectID string) string {
	return fmt.Sprintf("if (el.open) @get(%s, {filterSignals:{include:/^$/}, retry:'never'})", strconv.Quote(stitchSharePath(projectID, "share")))
}

func stitchSharePostAction(projectID, formID, action string) string {
	return fmt.Sprintf("@post(%s, {contentType:'form', selector:%s, filterSignals:{include:/^$/}, retry:'never'})", strconv.Quote(stitchSharePath(projectID, action)), strconv.Quote("#"+formID))
}
