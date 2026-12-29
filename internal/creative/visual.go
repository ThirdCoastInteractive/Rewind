package creative

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	_ "golang.org/x/image/webp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/library"
	"thirdcoast.systems/rewind/internal/poster"
)

func init() {
	register("visual_people", "Find up to 25 visible people by name, alias or show q. Use the returned id in character.data.person_id.", false, visualPeople)
	register("visual_find", "Filter character, skin, expression, location, prop, style, reference and lineup items by kind, person_id, character_id, status and q (aliases, style, costume, tags). For matching approved images use kind=reference and status=approved.", false, visualFind)
	register("visual_frame", "Preview JPEG from source_id (archive video UUID or media ID) at at_us. Optional crop [x,y,width,height] in fractions of the frame.", false, visualFrame)
	register("visual_capture", "Prepare a source-linked reference item for apply. Same as visual_frame plus name, tags, view and optional character_id, skin_id, expression_id, style_id, location_id, prop_id, person_id.", true, visualCapture)
	register("visual_sheet", "Labeled JPEG and provenance. Supply shot_id to select only approved matching references, or reference_ids (1–16). Optional lineup=true, heights and builds keyed by reference ID as ratios 0.5–1.5.", false, visualSheet)
	register("visual_lineup", "Prepare an editable lineup for apply with the same arguments as visual_sheet plus name.", true, visualLineup)
	register("visual_library", "Copy the selected image (id) into the shared thumbnail library as a deduplicated plate, returning its immutable version.", true, visualLibrary)
	validators = append(validators, validateVisual)
}

func vstr(m map[string]any, k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
func vnum(m map[string]any, k string) float64 {
	switch n := m[k].(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return 0
}
func vlist[T any](v any) []T {
	if a, ok := v.([]T); ok {
		return a
	}
	var out []T
	raw, _ := json.Marshal(v)
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}
func vadd(ids []string, id string) []string {
	if id != "" && !slices.Contains(ids, id) {
		return append(ids, id)
	}
	return ids
}
func vapproved(i Item) bool { return i.Status == "approved" || i.Status == "locked" }

func visualPeople(ctx context.Context, s Service, _ Project, a map[string]any) (Result, error) {
	query := vstr(a, "q")
	if query == "" || len(query) > 160 {
		return Result{}, errors.New("enter a name or alias of up to 160 bytes")
	}
	rows, err := s.DB.Queries(ctx).PeopleDirectoryPage(ctx, &db.PeopleDirectoryPageParams{TenantID: s.TenantID, Query: query, PageLimit: 25})
	if err != nil {
		return Result{}, err
	}
	out := []map[string]string{}
	for _, row := range rows {
		if row == nil || row.Hidden || row.Name == "" {
			continue
		}
		out = append(out, map[string]string{"id": row.ID.String(), "name": row.Name})
	}
	return Result{Value: out}, nil
}

var visualKinds = []string{"character", "skin", "expression", "style", "location", "prop", "reference", "lineup"}
var visualParents = []string{"character", "skin", "expression", "style", "location", "prop"}

func validateVisual(p Project) error {
	defaults := 0
	for _, i := range p.Items {
		if !slices.Contains(visualKinds, i.Kind) {
			continue
		}
		if i.Kind == "style" && i.Data["default"] == true && vapproved(i) {
			defaults++
		}
		if id := vstr(i.Data, "person_id"); id != "" {
			if _, err := uuid.Parse(id); err != nil {
				return fmt.Errorf("%s needs a person UUID", i.Name)
			}
		}
		character := vstr(i.Data, "character_id")
		if (i.Kind == "skin" || i.Kind == "expression") && character == "" {
			return fmt.Errorf("%s needs a character", i.Name)
		}
		for _, kind := range visualParents {
			id := vstr(i.Data, kind+"_id")
			if id == "" {
				continue
			}
			linked := p.Items[id]
			if linked.Kind != kind || id == i.ID {
				return fmt.Errorf("%s needs a valid %s", i.Name, kind)
			}
			if (kind == "expression" || kind == "skin") && vstr(linked.Data, "character_id") != character {
				return fmt.Errorf("%s belongs to a different character", linked.Name)
			}
		}
	}
	if defaults > 1 {
		return errors.New("choose only one approved project style")
	}
	return validateJobs(p)
}

func visualFind(_ context.Context, _ Service, p Project, a map[string]any) (Result, error) {
	out := []Item{}
	for _, i := range p.Items {
		if !slices.Contains(visualKinds, i.Kind) {
			continue
		}
		if kind := vstr(a, "kind"); kind != "" && i.Kind != kind {
			continue
		}
		if status := vstr(a, "status"); status != "" && i.Status != status {
			continue
		}
		cid := vstr(i.Data, "character_id")
		if i.Kind == "character" {
			cid = i.ID
		}
		c := p.Items[cid]
		if id := vstr(a, "character_id"); id != "" && id != cid {
			continue
		}
		if id := vstr(a, "person_id"); id != "" && id != vstr(i.Data, "person_id") && id != vstr(c.Data, "person_id") {
			continue
		}
		if q := strings.ToLower(vstr(a, "q")); q != "" {
			fields, _ := json.Marshal([]any{i, c, p.Items[vstr(i.Data, "style_id")], p.Items[vstr(i.Data, "skin_id")]})
			if !strings.Contains(strings.ToLower(string(fields)), q) {
				continue
			}
		}
		out = append(out, i)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return Result{Value: out}, nil
}

func visualFrame(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	id := vstr(a, "source_id")
	path, err := s.Source(ctx, p, id)
	if err != nil {
		return Result{}, err
	}
	at := vnum(a, "at_us")
	if at < 0 || at > 1e13 || math.Trunc(at) != at {
		return Result{}, errors.New("at_us must be a nonnegative integer")
	}
	shot, err := frames.Default.Get(ctx, frames.Asset{ID: id, File: path, Directory: filepath.Dir(path)}, []float64{at / 1e6}, "detail", 1600)
	if err != nil {
		return Result{}, err
	}
	if len(shot) == 0 || len(shot[0].JPEG) == 0 {
		return Result{}, errors.New("cannot decode that frame, check the timestamp and media")
	}
	f := shot[0]
	data := map[string]any{"at_us": int64(at), "actual_us": int64(math.Round(f.Sample * 1e6)), "mime": "image/jpeg", "frame_ref": f.Reference}
	if _, ok := p.Items[id]; ok {
		data["source_id"] = id
	} else {
		data["video_id"] = id
	}
	raw := f.JPEG
	if a["crop"] != nil {
		c := vlist[float64](a["crop"])
		if len(c) != 4 || c[0] < 0 || c[1] < 0 || c[2] <= 0 || c[3] <= 0 || c[0]+c[2] > 1.000001 || c[1]+c[3] > 1.000001 {
			return Result{}, errors.New("crop needs normalized x, y, width, height inside the frame")
		}
		raw, err = frames.CropJPEG(raw, c[0], c[1], c[2], c[3])
		if err != nil {
			return Result{}, err
		}
		data["crop"] = c
	}
	return Result{Value: data, MIME: "image/jpeg", Media: raw}, nil
}

func visualCapture(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	r, err := visualFrame(ctx, s, p, a)
	if err != nil {
		return Result{}, err
	}
	data := r.Value.(map[string]any)
	i := Item{ID: uuid.NewString(), Kind: "reference", Name: vstr(a, "name"), Status: "draft", Data: data}
	if i.Name == "" {
		i.Name = fmt.Sprintf("Frame %.3fs", vnum(data, "actual_us")/1e6)
	}
	i.Refs = vadd(i.Refs, vstr(data, "source_id"))
	for _, kind := range visualParents {
		key := kind + "_id"
		if id := vstr(a, key); id != "" {
			data[key] = id
			i.Refs = vadd(i.Refs, id)
		}
	}
	for _, k := range []string{"view", "person_id", "description", "tags", "observation_id"} {
		if a[k] != nil {
			data[k] = a[k]
		}
	}
	blob, err := s.SaveBlob(ctx, r.Media, r.MIME)
	if err != nil {
		return Result{}, err
	}
	data["blob"] = blob
	return Result{Value: i}, nil
}

// Decode only a bounded still. The source resolver handles project, owner and archive permissions.
func visualImage(ctx context.Context, s Service, p Project, id string) ([]byte, error) {
	item, ok := p.Items[id]
	if !ok {
		return nil, errors.New("missing image item")
	}
	if vstr(item.Data, "blob") == "" && vstr(item.Data, "library_version_id") == "" && vstr(item.Data, "video_id") != "" {
		r, err := visualFrame(ctx, s, p, map[string]any{"source_id": item.Data["video_id"], "at_us": item.Data["at_us"], "crop": item.Data["crop"]})
		return r.Media, err
	}
	path, err := s.Source(ctx, p, id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("image unavailable")
	}
	defer f.Close()
	config, _, err := image.DecodeConfig(f)
	if err != nil || config.Width > 8192 || config.Height > 8192 || config.Width*config.Height > 24e6 {
		return nil, errors.New("select a still JPEG, PNG or WebP up to 24 megapixels")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92})
	return buf.Bytes(), err
}

func visualLibrary(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	id := vstr(a, "id")
	raw, err := visualImage(ctx, s, p, id)
	if err != nil {
		return Result{}, err
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return Result{}, err
	}
	png, err := library.EncodePNG(img)
	if err != nil {
		return Result{}, err
	}
	store := library.New(s.DB, poster.ExportsDir())
	version, err := store.Save(ctx, library.SaveInput{Kind: "plate", Title: p.Items[id].Name, PNG: png, Owner: s.UserID, CreatedBy: s.UserID, Source: "upload", Tags: []string{"creative", id}})
	if err != nil {
		return Result{}, err
	}
	if _, err = store.Visible(ctx, version.AssetID, s.UserID); err != nil {
		return Result{}, err
	}
	return Result{Value: map[string]any{"library_version_id": version.ID.String(), "asset_id": version.AssetID.String(), "reference_id": id}}, nil
}

func visualSheet(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	ids := vlist[string](a["reference_ids"])
	lineup := a["lineup"] == true
	if id := vstr(a, "shot_id"); id != "" {
		spec, err := visualCompile(ctx, s, p, a)
		if err != nil {
			return Result{}, err
		}
		ids = vlist[string](spec.Value.(map[string]any)["reference_ids"])
	}
	if len(ids) == 0 || len(ids) > 16 {
		return Result{}, errors.New("select 1–16 images or assign approved references to the shot")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cols, w, h := min(4, len(ids)), 320, 280
	if lineup {
		cols, w, h = len(ids), 240, 438
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w*cols, h*((len(ids)+cols-1)/cols)))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.RGBA{22, 25, 32, 255}), image.Point{}, draw.Src)
	entries := []map[string]any{}
	for n, id := range ids {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		i := p.Items[id]
		raw, err := visualImage(ctx, s, p, id)
		if err != nil {
			return Result{}, fmt.Errorf("reference %d: %w", n+1, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			return Result{}, err
		}
		x, y := n%cols*w, n/cols*h
		dw, dh := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
		if lineup {
			height, build := 1., 1.
			if ratios, ok := a["heights"].(map[string]any); ok && ratios[id] != nil {
				height = vnum(ratios, id)
			}
			if ratios, ok := a["builds"].(map[string]any); ok && ratios[id] != nil {
				build = vnum(ratios, id)
			}
			if min(height, build) < 0.5 || max(height, build) > 1.5 {
				return Result{}, errors.New("lineup proportions must be 0.5–1.5")
			}
			dw, dh = min(float64(w-12), dw/dh*250*height*build), 250*height
		} else {
			scale := min(float64(w-12)/dw, float64(h-58)/dh)
			dw, dh = dw*scale, dh*scale
		}
		left, base := x+(w-int(dw))/2, y+h-51
		xdraw.ApproxBiLinear.Scale(canvas, image.Rect(left, base-int(dh), left+int(dw), base), img, img.Bounds(), draw.Src, nil)
		character := p.Items[vstr(i.Data, "character_id")]
		title := i.Name
		if character.ID != "" {
			title = character.Name + " / " + title
		}
		text := vstr(i.Data, "description")
		if text == "" {
			text = vstr(character.Data, "description")
		}
		label := font.Drawer{Dst: canvas, Face: basicfont.Face7x13, Src: image.White}
		for line, t := range []string{title, text, i.Status + " " + vstr(i.Data, "view")} {
			runes := []rune(t)
			label.Dot = fixed.P(x+6, base+15+line*15)
			label.DrawString(string(runes[:min(len(runes), (w-12)/7)]))
		}
		entries = append(entries, map[string]any{"reference": i, "label": title, "description": text})
	}
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: 88})
	return Result{MIME: "image/jpeg", Media: buf.Bytes(), Value: map[string]any{"reference_ids": ids, "entries": entries}}, err
}

func visualLineup(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	a["lineup"] = true
	sheet, err := visualSheet(ctx, s, p, a)
	if err != nil {
		return Result{}, err
	}
	blob, err := s.SaveBlob(ctx, sheet.Media, sheet.MIME)
	if err != nil {
		return Result{}, err
	}
	ids := sheet.Value.(map[string]any)["reference_ids"].([]string)
	name := vstr(a, "name")
	if name == "" {
		name = "Cast lineup"
	}
	return Result{Value: Item{ID: uuid.NewString(), Kind: "lineup", Name: name, Status: "draft", Refs: ids, Data: map[string]any{"blob": blob, "mime": sheet.MIME, "reference_ids": ids, "heights": a["heights"], "builds": a["builds"]}}}, nil
}
