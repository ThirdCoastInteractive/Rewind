package creative

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"thirdcoast.systems/rewind/internal/stitch"
)

func init() {
	register("story_template", "Preview or instantiate an existing Stitch arrangement with stitch_id, optional stitch_revision, title, video_id for the first media shot, replacements {segment_or_clip_id:video_id}, titles {overlay_or_title_id:text}. Add commit:true to create a separate cut. Saves no changes to the source.", true, storyTemplate)
}
func storyTemplate(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	var in struct {
		ID           string            `json:"stitch_id"`
		Revision     *int64            `json:"stitch_revision"`
		Title        string            `json:"title"`
		Video        string            `json:"video_id"`
		Replacements map[string]string `json:"replacements"`
		Titles       map[string]string `json:"titles"`
		Commit       bool              `json:"commit"`
	}
	if err := storyRead(a, &in); err != nil {
		return Result{}, err
	}
	id, err := projectID(in.ID)
	if err != nil {
		return Result{}, err
	}
	store := stitch.NewStore(s.DB)
	snap, err := store.ReadSnapshot(ctx, s.UserID, id)
	if err != nil {
		return Result{}, err
	}
	if in.Revision != nil && *in.Revision != snap.Revision {
		return Result{}, fmt.Errorf("source revision changed to %d; inspect the new arrangement before using it", snap.Revision)
	}
	d := snap.Document
	if in.Replacements == nil {
		in.Replacements = map[string]string{}
	}
	if in.Title != "" {
		d.Title = in.Title
	} else {
		d.Title += " · Alternate"
	}
	if in.Video != "" {
		for _, seg := range stitch.OrderedSegments(d) {
			if seg.VideoID != "" {
				in.Replacements[seg.ID] = in.Video
				in.Video = ""
				break
			}
		}
		if in.Video != "" {
			return Result{}, fmt.Errorf("template contains no footage to replace")
		}
	}
	if err := applyStoryTemplate(&d, p, in.Replacements, in.Titles); err != nil {
		return Result{}, err
	}
	if s.AllowVideo != nil {
		for _, seg := range d.Segments {
			if seg.VideoID != "" && !s.AllowVideo(seg.VideoID) {
				return Result{}, ErrMissing
			}
		}
		for _, track := range d.Tracks {
			for _, c := range track.Clips {
				if !s.AllowVideo(c.VideoID) {
					return Result{}, ErrMissing
				}
			}
		}
	}
	if !in.Commit {
		return Result{Value: map[string]any{"stitch_revision": snap.Revision, "document": d, "duration_us": stitch.DocumentEndUS(d)}}, nil
	}
	images := map[string][]byte{}
	remaining := int64(128 << 20)
	for _, o := range d.Overlays {
		if o.AssetID == "" || images[o.AssetID] != nil {
			continue
		}
		asset, err := projectID(o.AssetID)
		if err != nil {
			return Result{}, err
		}
		im, err := store.GetAsset(ctx, s.UserID, id, asset)
		if err != nil {
			return Result{}, err
		}
		f, err := os.Open(im.Path)
		if err != nil {
			return Result{}, fmt.Errorf("template image unavailable")
		}
		raw, err := io.ReadAll(io.LimitReader(f, min(remaining, 20<<20)+1))
		f.Close()
		if err != nil || int64(len(raw)) > remaining || len(raw) > 20<<20 {
			return Result{}, fmt.Errorf("template image unavailable or exceeds size limit")
		}
		remaining -= int64(len(raw))
		images[o.AssetID] = raw
	}
	return saveStoryDocument(ctx, s, p, d, images, fmt.Sprintf("template/%s/%d", id.String(), snap.Revision), nil)
}
func applyStoryTemplate(d *stitch.Document, p Project, repl, titles map[string]string) error {
	changed := map[string]bool{}
	for n := range d.Segments {
		seg := &d.Segments[n]
		seg.Legacy = nil
		if t, ok := titles[seg.ID]; ok && seg.Type == "title" {
			seg.Text = t
			delete(titles, seg.ID)
		}
		key, ok := repl[seg.ID]
		if !ok {
			continue
		}
		if strings.TrimSpace(key) == "" || seg.AudioSplit || seg.ExportJobID != "" || seg.VideoID == "" {
			return fmt.Errorf("segment %s needs an ordinary video source", seg.ID)
		}
		src, err := storyVideo(p, key)
		if err != nil {
			return err
		}
		seg.VideoID = src
		seg.Type = "video"
		seg.SourceInUS = 0
		seg.ClipStartUS = 0
		seg.ClipID = ""
		changed[seg.ID] = true
		delete(repl, seg.ID)
		for j := range d.Tracks {
			for k := range d.Tracks[j].Clips {
				c := &d.Tracks[j].Clips[k]
				if c.ID == "sound~"+seg.ID {
					c.VideoID = src
					c.SourceInUS = c.StartUS - seg.StartUS
				}
			}
		}
	}
	for j := range d.Tracks {
		for k := range d.Tracks[j].Clips {
			c := &d.Tracks[j].Clips[k]
			if key, ok := repl[c.ID]; ok {
				src, err := storyVideo(p, key)
				if err != nil {
					return err
				}
				c.VideoID = src
				c.SourceInUS = 0
				delete(repl, c.ID)
			}
		}
	}
	for j := range d.Overlays {
		o := &d.Overlays[j]
		if t, ok := titles[o.ID]; ok && o.Kind == "text" && !o.Locked {
			o.Text = t
			delete(titles, o.ID)
		}
	}
	for j := range d.Captions {
		c := &d.Captions[j]
		if changed[c.SegmentID] && c.SourceVideoID != "" {
			c.SourceVideoID = ""
			c.SourceHash = ""
			c.SourceStartUS = 0
			c.SourceEndUS = 0
			c.Words = nil
			c.AlignmentKey = ""
			c.Alignment = ""
			c.Style.WordHighlight = false
		}
	}
	if len(repl)+len(titles) > 0 {
		return fmt.Errorf("template has an unknown or locked replacement target")
	}
	return stitch.Validate(*d)
}
