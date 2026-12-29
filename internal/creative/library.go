package creative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// The index projects only the current owner/tenant heads. An asset ID stays
// constant across revisions. Version pins all its media and guide references.
type BrandingQuery struct {
	Query    string `json:"query,omitempty"`
	Brand    string `json:"brand,omitempty"`
	Show     string `json:"show,omitempty"`
	Role     string `json:"role,omitempty"`
	Status   string `json:"status,omitempty"`
	Vocals   string `json:"vocals,omitempty"`
	Aspect   string `json:"aspect,omitempty"`
	Favorite bool   `json:"favorite,omitempty"`
	MinUS    int64  `json:"min_us,omitempty"`
	MaxUS    int64  `json:"max_us,omitempty"`
}

type BrandingAsset struct {
	ID            string               `json:"asset_id"`
	ProjectID     string               `json:"project_id"`
	Production    string               `json:"production"`
	ItemID        string               `json:"item_id"`
	Version       int64                `json:"version"`
	Name          string               `json:"name"`
	Code          string               `json:"code"`
	Tags          []string             `json:"tags"`
	Brand         string               `json:"brand"`
	Show          string               `json:"show"`
	Status        string               `json:"status"`
	Role          string               `json:"role"`
	Favorite      bool                 `json:"favorite"`
	Vocals        string               `json:"vocals"`
	DurationUS    int64                `json:"duration_us"`
	Width         int                  `json:"width"`
	Height        int                  `json:"height"`
	Aspect        string               `json:"aspect"`
	AudioMode     string               `json:"audio_mode"`
	AudioIncluded bool                 `json:"audio_included"`
	Artwork       *BrandingSource      `json:"artwork,omitempty"`
	Render        *BrandingSource      `json:"render,omitempty"`
	Cue           *BrandingSource      `json:"cue,omitempty"`
	Motion        string               `json:"motion,omitempty"`
	Title         string               `json:"title,omitempty"`
	Color         string               `json:"color,omitempty"`
	Guides        map[string][]float64 `json:"guides,omitempty"`
	Members       []string             `json:"members,omitempty"`
}

type BrandingSource struct {
	ID         string `json:"item_id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	MIME       string `json:"mime"`
	VideoID    string `json:"video_id,omitempty"`
	Job        string `json:"archive_job,omitempty"`
	DurationUS int64  `json:"duration_us"`
}

func firstText(data map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := vstr(data, k); v != "" {
			return v
		}
	}
	return ""
}

func brandingRole(i Item) string {
	switch i.Kind {
	case "end_card", "brand", "logo", "station_id", "intro", "bed", "package":
		if i.Kind == "brand" {
			return "package"
		}
		return i.Kind
	}
	role := strings.ReplaceAll(strings.ToLower(vstr(i.Data, "role")), " ", "_")
	switch role {
	case "end_card", "intro", "station_id", "bed", "bumper", "logo":
		return role
	case "endcard", "outro":
		return "end_card"
	case "opener":
		return "intro"
	}
	if i.Kind == "bumper" || i.Kind == "sample" {
		return "bumper"
	}
	if vstr(i.Data, "bed_id") != "" {
		return "bed"
	}
	return ""
}

func brandingAspect(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	a, b := w, h
	for b != 0 {
		a, b = b, a%b
	}
	return fmt.Sprintf("%d:%d", w/a, h/a)
}

func brandingSource(i Item) *BrandingSource {
	if i.ID == "" {
		return nil
	}
	return &BrandingSource{ID: i.ID, Name: i.Name, Status: i.Status, MIME: vstr(i.Data, "mime"), VideoID: vstr(i.Data, "video_id"), Job: vstr(i.Data, "archive_job"), DurationUS: int64(vnum(i.Data, "duration_us"))}
}

func projectAsset(p Project, i Item) BrandingAsset {
	d := i.Data
	role := brandingRole(i)
	a := BrandingAsset{ID: p.ID + "/" + i.ID, ProjectID: p.ID, Production: p.Name, ItemID: i.ID, Version: p.Revision, Name: i.Name,
		Status: i.Status, Role: role, Code: firstText(d, "cue_code", "code"), Tags: vlist[string](d["tags"]), Brand: firstText(d, "brand", "channel"),
		Show: firstText(d, "source_show", "show"), Vocals: vstr(d, "vocals"), Favorite: d["favorite"] == true,
		Title: vstr(d, "title"), Motion: vstr(d, "motion"), Color: vstr(d, "color"), AudioMode: "none"}
	pack := p.Items[vstr(d, "brand_id")]
	if a.Brand == "" {
		a.Brand = firstText(pack.Data, "brand", "channel", "show")
	}
	if a.Brand == "" {
		a.Brand = firstText(d, "family", "show")
	}
	if a.Brand == "" {
		a.Brand = strings.TrimSpace(strings.SplitN(p.Name, "·", 2)[0])
	}
	render := p.Items[firstText(d, "render_id", "rendered_video_id", "video_item_id")]
	art := p.Items[vstr(d, "image_id")]
	cue := p.Items[firstText(d, "music_id", "cue_id")]
	if role == "package" {
		a.Members = i.Refs
		// Audition the first linked card, or the artwork and first cue.
		for _, id := range i.Refs {
			member := p.Items[id]
			if member.Kind == "end_card" {
				card := projectAsset(p, member)
				a.Render, a.Artwork, a.Cue = card.Render, card.Artwork, card.Cue
				a.Guides, a.Title, a.Motion, a.Color = card.Guides, card.Title, card.Motion, card.Color
				a.Width, a.Height, a.Aspect, a.DurationUS = card.Width, card.Height, card.Aspect, card.DurationUS
				a.AudioMode, a.AudioIncluded = card.AudioMode, card.AudioIncluded
				return a
			}
			if art.ID == "" && strings.HasPrefix(vstr(member.Data, "mime"), "image/") {
				art = member
			}
			if cue.ID == "" && (member.Kind == "bumper" || strings.HasPrefix(vstr(member.Data, "mime"), "audio/")) {
				cue = member
			}
		}
	}
	mime := vstr(d, "mime")
	switch {
	case strings.HasPrefix(mime, "image/") || d["library_version_id"] != nil:
		art = i
	case strings.HasPrefix(mime, "audio/") || d["bed_id"] != nil:
		cue = i
	case strings.HasPrefix(mime, "video/") || vstr(d, "video_id") != "":
		render = i
	}
	a.Artwork, a.Render, a.Cue = brandingSource(art), brandingSource(render), brandingSource(cue)
	for _, m := range []map[string]any{d, render.Data, art.Data, cue.Data} {
		if a.DurationUS == 0 {
			a.DurationUS = int64(vnum(m, "duration_us"))
		}
		if a.Width == 0 {
			a.Width = int(vnum(m, "width"))
			a.Height = int(vnum(m, "height"))
		}
		if a.Vocals == "" {
			a.Vocals = vstr(m, "vocals")
		}
	}
	if a.Code == "" {
		a.Code = firstText(cue.Data, "cue_code", "code")
	}
	if a.Code == "" {
		for _, name := range []string{i.Name, cue.Name} {
			if code, _, ok := strings.Cut(name, " · "); ok && strings.Contains(code, "-") {
				a.Code = code
				break
			}
		}
	}
	if cue.ID != "" && cue.ID != i.ID {
		a.Tags = append(slices.Clone(a.Tags), vlist[string](cue.Data["tags"])...)
		a.Favorite = a.Favorite || cue.Data["favorite"] == true
	}
	a.Aspect = brandingAspect(a.Width, a.Height)
	if a.Aspect == "" {
		a.Aspect = vstr(d, "aspect")
	}
	if a.Cue != nil {
		a.AudioMode = "cue"
	}
	if a.Render != nil {
		a.AudioIncluded = d["audio_included"] == true || render.Data["audio_included"] == true
		switch {
		case a.AudioIncluded:
			a.AudioMode = "included"
		case a.Cue != nil:
			a.AudioMode = "paired"
		case d["audio_included"] == false || render.Data["audio_included"] == false:
			a.AudioMode = "silent"
		default:
			a.AudioMode = "unknown"
		}
	}
	if role == "end_card" {
		a.Guides = map[string][]float64{}
		for _, k := range []string{"video", "subscribe", "heading"} {
			if b := vlist[float64](d[k]); len(b) == 4 {
				a.Guides[k] = b
			}
		}
	}
	return a
}

func (a BrandingAsset) Matches(q BrandingQuery) bool {
	if q.Favorite && !a.Favorite || a.DurationUS < q.MinUS || q.MaxUS > 0 && a.DurationUS > q.MaxUS {
		return false
	}
	for _, pair := range [][2]string{{q.Brand, a.Brand}, {q.Show, a.Show}, {q.Role, a.Role}, {q.Status, a.Status}, {q.Aspect, a.Aspect}, {q.Vocals, a.Vocals}} {
		if pair[0] != "" && !strings.EqualFold(pair[0], pair[1]) {
			return false
		}
	}
	names := []string{a.Name, a.Code, a.ItemID, a.Production, a.Brand, a.Show, strings.ReplaceAll(a.Role, "_", " "), strings.Join(a.Tags, " ")}
	if a.Cue != nil {
		names = append(names, a.Cue.Name)
	}
	haystack := strings.ToLower(strings.Join(names, " "))
	for _, w := range strings.Fields(strings.ToLower(q.Query)) {
		if !strings.Contains(haystack, w) {
			return false
		}
	}
	return true
}

// Recheck external media permissions even when a production also has a local blob.
func (s Service) brandAccess(ctx context.Context, p Project, a BrandingAsset) bool {
	if !s.UserID.Valid || !s.TenantID.Valid || a.Role == "" {
		return false
	}
	for _, m := range []*BrandingSource{a.Render, a.Cue, a.Artwork} {
		if m == nil {
			continue
		}
		if m.VideoID != "" {
			id, e := projectID(m.VideoID)
			if e != nil || s.AllowVideo != nil && !s.AllowVideo(id.String()) {
				return false
			}
			if _, e = s.DB.Queries(ctx).GetVideoPreviewMetadataByTenant(ctx, &db.GetVideoPreviewMetadataByTenantParams{ID: id, TenantID: s.TenantID}); e != nil {
				return false
			}
		}
		if vstr(p.Items[m.ID].Data, "library_version_id") != "" {
			if _, e := s.Source(ctx, p, m.ID); e != nil {
				return false
			}
		}
	}
	return true
}

// Existing uploads and archive links may only have a MIME type. Resolve
// missing metadata locally, once per file per search, after access checks.
func (s Service) fillBrandingMedia(ctx context.Context, p Project, a *BrandingAsset, probes map[string]brandProbe) {
	source := a.Render
	if source == nil {
		source = a.Artwork
	}
	if source == nil && a.DurationUS == 0 {
		source = a.Cue
	}
	if source == nil || a.Width > 0 && a.Height > 0 && a.DurationUS > 0 && a.AudioMode != "unknown" {
		return
	}
	path, e := s.brandingPath(ctx, p, source, source == a.Render && source.VideoID != "")
	if e != nil {
		return
	}
	meta, ok := probes[path]
	if !ok {
		meta, _ = probeBrand(ctx, path)
		probes[path] = meta
	}
	if meta.width > 0 && source != a.Cue {
		a.Width, a.Height = meta.width, meta.height
		a.Aspect = brandingAspect(a.Width, a.Height)
	}
	if source == a.Render && a.AudioMode == "unknown" {
		if meta.hasAudio {
			a.AudioMode = "included"
			a.AudioIncluded = true
		} else if meta.width > 0 {
			a.AudioMode = "silent"
		}
	}
	if a.DurationUS == 0 {
		a.DurationUS = max(meta.duration, meta.audio)
	}
}

func (s Service) SearchBranding(ctx context.Context, q BrandingQuery) ([]BrandingAsset, error) {
	if !s.UserID.Valid || !s.TenantID.Valid {
		return nil, ErrMissing
	}
	out := []BrandingAsset{}
	probes := map[string]brandProbe{}
	// Defer only the filters that may need a missing file property.
	metadata := q
	metadata.Aspect, metadata.MinUS, metadata.MaxUS = "", 0, 0
	params := db.CreativeBrandingProjectsParams{OwnerID: s.UserID, TenantID: s.TenantID, ProjectID: pgtype.UUID{Valid: true}}
	for {
		rows, e := s.DB.Queries(ctx).CreativeBrandingProjects(ctx, &params)
		if e != nil {
			return nil, e
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			params.ProjectID = r.ProjectID
			var p Project
			if e = json.Unmarshal(r.Document, &p); e != nil {
				return nil, e
			}
			for _, id := range sortedItemIDs(p) {
				i := p.Items[id]
				if brandingRole(i) == "" {
					continue
				}
				a := projectAsset(p, i)
				if !a.Matches(metadata) || !s.brandAccess(ctx, p, a) {
					continue
				}
				s.fillBrandingMedia(ctx, p, &a, probes)
				if a.Matches(q) {
					out = append(out, a)
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b BrandingAsset) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

type BrandingSelection struct {
	AssetID string `json:"asset_id"`
	Version int64  `json:"version"`
}

func (s Service) inspectBranding(ctx context.Context, in BrandingSelection) (Project, BrandingAsset, error) {
	project, item, ok := strings.Cut(in.AssetID, "/")
	if !ok || in.Version <= 0 {
		return Project{}, BrandingAsset{}, errors.New("asset_id and version required")
	}
	p, e := s.Read(ctx, project, 0)
	if e != nil {
		return Project{}, BrandingAsset{}, e
	}
	if p.Revision != in.Version {
		return Project{}, BrandingAsset{}, ErrConflict
	}
	a := projectAsset(p, p.Items[item])
	if !s.brandAccess(ctx, p, a) {
		return Project{}, BrandingAsset{}, ErrMissing
	}
	return p, a, nil
}
func (s Service) InspectBranding(ctx context.Context, in BrandingSelection) (BrandingAsset, error) {
	p, a, e := s.inspectBranding(ctx, in)
	if e == nil {
		s.fillBrandingMedia(ctx, p, &a, map[string]brandProbe{})
	}
	return a, e
}
