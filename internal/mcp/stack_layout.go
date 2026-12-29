package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

type suggestStackArgs struct {
	VideoID   string  `json:"video_id"`
	Timestamp float64 `json:"timestamp"`
	FacePane  string  `json:"face_pane,omitempty"`
	Panes     string  `json:"panes,omitempty"`
	Split     string  `json:"split,omitempty"`
	Refresh   bool    `json:"refresh,omitempty"`
}

type getSourceLayoutArgs struct {
	VideoID string `json:"video_id"`
}

func registerStackLayoutTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "suggest_stack_layout",
		Description: "Propose a two_speakers or screen_hosts layout for a vertical short from stored face boxes. 3 panes are supported. Host crops are expanded so a costume change is less likely to clip the face. panes is auto, 2, or 3. auto tries 3 and falls back to 2. Optional split is 50/50 (default) or 60/40 for two-pane results. Names two panes screen and host, or three panes screen, host_a, and host_b. Reads face_observations near the timestamp. Does not run face detection or CLIP. Skips saving when no stored host face is inside the crop or host crops disagree. Does not edit the project.",
	}, suggestStackLayout(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_source_layout",
		Description: "Read the saved screen and host crop layout for a source video. Does not recompute.",
	}, getSourceLayout(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "clear_source_layout",
		Description: "Clear the saved source layout for one accessible video. Requires mcp:write and workspace access when scoped. The next suggest_stack_layout call reads stored faces again.",
	}, clearSourceLayout(dbc))
}

func suggestStackLayout(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *suggestStackArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *suggestStackArgs) (*mcpsdk.CallToolResult, any, error) {
		if strings.TrimSpace(a.VideoID) == "" || !finiteNumber(a.Timestamp) || a.Timestamp < 0 {
			return nil, nil, fmt.Errorf("video_id and a non-negative timestamp are required")
		}
		pane := strings.TrimSpace(a.FacePane)
		if pane == "" {
			pane = "top"
		}
		if pane != "top" && pane != "bottom" {
			return nil, nil, fmt.Errorf("face_pane must be top or bottom")
		}
		panes := strings.TrimSpace(a.Panes)
		if panes == "" {
			panes = "auto"
		}
		if panes != "auto" && panes != "2" && panes != "3" {
			return nil, nil, fmt.Errorf("panes must be auto, 2, or 3")
		}
		split := strings.TrimSpace(a.Split)
		if split == "" {
			split = "50/50"
		}
		if split != "50/50" && split != "60/40" {
			return nil, nil, fmt.Errorf("split must be 50/50 or 60/40")
		}
		videoID, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWorkspaceVideo(ctx, dbc.Queries(ctx), videoID); err != nil {
			return nil, nil, err
		}
		// A saved layout is not evidence about this scene. Read the stored
		// face index at the requested timestamp.
		times := stackSampleTimes(a.Timestamp)
		type scoredFrame struct {
			proposal stitch.StackProposal
			at       float64
			faces    vision.Prediction
		}
		scored := make([]scoredFrame, 0, len(times))
		for _, at := range times {
			faces, sampleAt, faceErr := storedFacePrediction(ctx, dbc, a.VideoID, at)
			if faceErr != nil {
				return nil, nil, fmt.Errorf("stored faces at %v: %w", at, faceErr)
			}
			if len(faces.Faces) == 0 || faces.Width <= 0 || faces.Height <= 0 {
				continue
			}
			proposal, err := scoreStackFromStoredFaces(faces, panes, pane == "top", split)
			if err != nil {
				return nil, nil, fmt.Errorf("host layout from stored faces failed at %v: %w", at, err)
			}
			if !hostLayoutHasDetectedFaces(faces, proposal.Layout, faces.Width, faces.Height) {
				continue
			}
			if sampleAt >= 0 {
				at = sampleAt
			}
			scored = append(scored, scoredFrame{proposal: proposal, at: at, faces: faces})
		}
		if len(scored) == 0 {
			return nil, nil, fmt.Errorf("no stored host face inside a proposed crop at %.3f", a.Timestamp)
		}
		best := scored[0]
		for _, item := range scored[1:] {
			if item.proposal.Margin > best.proposal.Margin {
				best = item
			}
		}
		layouts := make([]stitch.TeaserLayout, len(scored))
		for i, item := range scored {
			layouts[i] = item.proposal.Layout
		}
		if len(scored) != len(times) || hostCropsDisagree(layouts) {
			best.proposal.Confident = false
		}
		if err := persistSuggestedSourceLayout(ctx, dbc, videoID, best.proposal, best.faces, best.faces.Width, best.faces.Height); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"layout":             best.proposal.Layout,
			"confident":          best.proposal.Confident,
			"face_score":         best.proposal.FaceScore,
			"content_score":      best.proposal.ContentScore,
			"margin":             best.proposal.Margin,
			"content_source":     best.proposal.ContentSource,
			"face_pane":          pane,
			"panes":              panes,
			"split":              split,
			"sampled_timestamps": times,
			"frame": map[string]any{
				"requested_timestamp": a.Timestamp,
				"actual_timestamp":    best.at,
				"width":               best.faces.Width,
				"height":              best.faces.Height,
				"spatial_coverage":    "stored_face_observations",
			},
			"note": "Host crops come from stored face boxes within 2.5 seconds of the timestamp. A saved layout is per video and is skipped when the host crops disagree. Confidence requires every sampled time and all visible host panes to agree.",
		})
	}
}

func persistSuggestedSourceLayout(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, proposal stitch.StackProposal, faces vision.Prediction, width, height int) error {
	if !proposal.Confident || !hostLayoutHasDetectedFaces(faces, proposal.Layout, width, height) {
		return nil
	}
	raw, err := json.Marshal(proposal.Layout)
	if err != nil {
		return err
	}
	return dbc.Queries(ctx).UpsertStitchSourceLayout(ctx, &db.UpsertStitchSourceLayoutParams{
		VideoID: videoID, Layout: raw, Confident: true, FaceVerified: true,
	})
}

func hostLayoutHasDetectedFaces(prediction vision.Prediction, layout stitch.TeaserLayout, width, height int) bool {
	if width <= 0 || height <= 0 || len(prediction.Faces) == 0 {
		return false
	}
	renderLayout := &ffmpeg.Layout{Mode: layout.Mode, Split: layout.Split, Fit: layout.Fit}
	for _, crop := range layout.Crops {
		renderLayout.Crops = append(renderLayout.Crops, ffmpeg.LayoutCrop{X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height})
	}
	panes, err := ffmpeg.ResolveLayoutPanes(renderLayout, 1080, 1920)
	if err != nil || len(panes) != len(layout.Crops) {
		return false
	}
	var hosts []stitch.TeaserCrop
	var placements []ffmpeg.CropPlacement
	for index, crop := range layout.Crops {
		if crop.Name == "host" || crop.Name == "host_a" || crop.Name == "host_b" {
			pane := panes[index]
			placement, err := ffmpeg.ResolveCropPlacement(width, height, crop.X, crop.Y, crop.Width, crop.Height, float64(pane.Width)/float64(pane.Height), layout.Fit)
			if err != nil {
				return false
			}
			hosts = append(hosts, crop)
			placements = append(placements, placement)
		}
	}
	if len(hosts) == 0 {
		return false
	}
	matched := make(map[int]bool)
	for hostIndex, crop := range hosts {
		found := -1
		for i, face := range prediction.Faces {
			if matched[i] || face.Score < .7 || math.IsNaN(face.Score) || math.IsInf(face.Score, 0) {
				continue
			}
			x1, okX1 := face.Box["x1"]
			y1, okY1 := face.Box["y1"]
			x2, okX2 := face.Box["x2"]
			y2, okY2 := face.Box["y2"]
			if !okX1 || !okY1 || !okX2 || !okY2 || x1 < 0 || y1 < 0 || x2 <= x1 || y2 <= y1 || x2 > width || y2 > height {
				continue
			}
			fx1, fy1 := float64(x1)/float64(width), float64(y1)/float64(height)
			fx2, fy2 := float64(x2)/float64(width), float64(y2)/float64(height)
			p := placements[hostIndex]
			visible := p.Left+fx1*p.Width >= 0 && p.Left+fx2*p.Width <= 1 && p.Top+fy1*p.Height >= 0 && p.Top+fy2*p.Height <= 1
			if visible && fx1 >= crop.X && fx2 <= crop.X+crop.Width && fy1 >= crop.Y && fy2 <= crop.Y+crop.Height {
				found = i
				break
			}
		}
		if found < 0 {
			return false
		}
		matched[found] = true
	}
	return true
}

func stackSampleTimes(timestamp float64) []float64 {
	raw := []float64{timestamp - 2, timestamp, timestamp + 2}
	out := make([]float64, 0, len(raw))
	for _, v := range raw {
		if v < 0 {
			v = 0
		}
		dup := false
		for _, prev := range out {
			if math.Abs(prev-v) < 0.05 {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, v)
		}
	}
	return out
}

func hostCropsDisagree(layouts []stitch.TeaserLayout) bool {
	if len(layouts) < 2 {
		return false
	}
	for _, layout := range layouts[1:] {
		base := layouts[0]
		if layout.Mode != base.Mode || layout.Split != base.Split || len(layout.Crops) != len(base.Crops) {
			return true
		}
		for i, crop := range layout.Crops {
			if crop.Name != "host" && crop.Name != "host_a" && crop.Name != "host_b" {
				continue
			}
			prior := base.Crops[i]
			if crop.Name != prior.Name || math.Abs(crop.X-prior.X) > .05 || math.Abs(crop.Y-prior.Y) > .05 || math.Abs(crop.Width-prior.Width) > .05 || math.Abs(crop.Height-prior.Height) > .05 {
				return true
			}
		}
	}
	return false
}

func namedHostCrop(layout stitch.TeaserLayout) (stitch.TeaserCrop, bool) {
	for _, crop := range layout.Crops {
		if crop.Name == "host" || crop.Name == "host_a" {
			return crop, true
		}
	}
	return stitch.TeaserCrop{}, false
}

func spread(vs []float64) float64 {
	if len(vs) < 2 {
		return 0
	}
	lo, hi := vs[0], vs[0]
	for _, v := range vs[1:] {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	return hi - lo
}

func storedFacePrediction(ctx context.Context, dbc *db.DatabaseConnection, videoID string, at float64) (vision.Prediction, float64, error) {
	rows, err := poster.LoadFacesNear(ctx, dbc, videoID, at)
	if err != nil {
		return vision.Prediction{}, 0, err
	}
	if len(rows) == 0 {
		return vision.Prediction{}, at, nil
	}
	width, height := rows[0].FrameW, rows[0].FrameH
	pred := vision.Prediction{Width: width, Height: height, Faces: make([]vision.Face, 0, len(rows))}
	for _, row := range rows {
		if row.FrameW != width || row.FrameH != height || width <= 0 || height <= 0 {
			continue
		}
		x2 := int(math.Round(row.X + row.W))
		y2 := int(math.Round(row.Y + row.H))
		if x2 > width {
			x2 = width
		}
		if y2 > height {
			y2 = height
		}
		x1 := int(math.Round(row.X))
		y1 := int(math.Round(row.Y))
		if x1 < 0 {
			x1 = 0
		}
		if y1 < 0 {
			y1 = 0
		}
		if x2 <= x1 || y2 <= y1 {
			continue
		}
		pred.Faces = append(pred.Faces, vision.Face{
			Score: row.Score,
			Box:   map[string]int{"x1": x1, "y1": y1, "x2": x2, "y2": y2},
		})
	}
	return pred, rows[0].SampleTs, nil
}

func scoreStackFromStoredFaces(pred vision.Prediction, panes string, faceOnTop bool, split string) (stitch.StackProposal, error) {
	if pred.Width <= 0 || pred.Height <= 0 || len(pred.Faces) == 0 {
		return stitch.StackProposal{}, fmt.Errorf("no stored faces")
	}
	aspect := float64(pred.Width) / float64(pred.Height)
	faceCrops := stitch.FacecamWindows(aspect)
	watchCrops := stitch.WatchedWindows()
	faceRows := make([]stitch.RegionScore, 0, len(faceCrops))
	for _, crop := range faceCrops {
		faceRows = append(faceRows, stitch.RegionScore{Crop: crop, Face: faceOverlap(pred, crop)})
	}
	watchRows := make([]stitch.RegionScore, 0, len(watchCrops))
	for _, crop := range watchCrops {
		overlap := faceOverlap(pred, crop)
		watchRows = append(watchRows, stitch.RegionScore{Crop: crop, Face: overlap, Content: 1 - overlap})
	}
	proposal, err := proposePanes(faceRows, watchRows, aspect, panes, faceOnTop, split)
	if err != nil {
		return proposal, err
	}
	proposal.ContentSource = "stored_faces"
	proposal.Confident = proposal.FaceScore >= 0.5
	return proposal, nil
}

func faceOverlap(pred vision.Prediction, crop stitch.TeaserCrop) float64 {
	if pred.Width <= 0 || pred.Height <= 0 {
		return 0
	}
	best := 0.0
	fw, fh := float64(pred.Width), float64(pred.Height)
	for _, face := range pred.Faces {
		if face.Score < 0.7 || math.IsNaN(face.Score) || math.IsInf(face.Score, 0) {
			continue
		}
		x1, okX1 := face.Box["x1"]
		y1, okY1 := face.Box["y1"]
		x2, okX2 := face.Box["x2"]
		y2, okY2 := face.Box["y2"]
		if !okX1 || !okY1 || !okX2 || !okY2 || x2 <= x1 || y2 <= y1 {
			continue
		}
		fx1, fy1 := float64(x1)/fw, float64(y1)/fh
		fx2, fy2 := float64(x2)/fw, float64(y2)/fh
		area := (fx2 - fx1) * (fy2 - fy1)
		if area <= 0 {
			continue
		}
		ix0, iy0 := math.Max(fx1, crop.X), math.Max(fy1, crop.Y)
		ix1, iy1 := math.Min(fx2, crop.X+crop.Width), math.Min(fy2, crop.Y+crop.Height)
		if ix1 <= ix0 || iy1 <= iy0 {
			continue
		}
		if frac := ((ix1 - ix0) * (iy1 - iy0)) / area; frac > best {
			best = frac
		}
	}
	return best
}

func proposePanes(faceRows, watchRows []stitch.RegionScore, aspect float64, panes string, faceOnTop bool, split string) (stitch.StackProposal, error) {
	if panes == "2" {
		return stitch.ProposeStack(faceRows, watchRows, aspect, faceOnTop, split)
	}
	proposal, err := stitch.ProposeScreenHosts(faceRows, watchRows, aspect)
	if panes == "auto" && errors.Is(err, stitch.ErrNoSecondHost) {
		return stitch.ProposeStack(faceRows, watchRows, aspect, faceOnTop, split)
	}
	return proposal, err
}

func confidentSourceLayout(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (stitch.TeaserLayout, bool, error) {
	row, err := dbc.Queries(ctx).GetStitchSourceLayout(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return stitch.TeaserLayout{}, false, nil
	}
	if err != nil {
		return stitch.TeaserLayout{}, false, err
	}
	if row == nil || !row.Confident || !row.FaceVerified {
		return stitch.TeaserLayout{}, false, nil
	}
	layout, ok := decodeSourceLayout(row.Layout)
	if !ok {
		return stitch.TeaserLayout{}, false, nil
	}
	return layout, true, nil
}

func decodeSourceLayout(raw []byte) (stitch.TeaserLayout, bool) {
	var layout stitch.TeaserLayout
	if err := json.Unmarshal(raw, &layout); err != nil || layout.Validate() != nil {
		return stitch.TeaserLayout{}, false
	}
	return layout, true
}

func getSourceLayout(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *getSourceLayoutArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *getSourceLayoutArgs) (*mcpsdk.CallToolResult, any, error) {
		if strings.TrimSpace(a.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		videoID, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWorkspaceVideo(ctx, dbc.Queries(ctx), videoID); err != nil {
			return nil, nil, err
		}
		row, err := dbc.Queries(ctx).GetStitchSourceLayout(ctx, videoID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && row == nil) {
			return nil, nil, fmt.Errorf("no saved layout for this video")
		}
		if err != nil {
			return nil, nil, err
		}
		layout, ok := decodeSourceLayout(row.Layout)
		if !ok {
			return nil, nil, fmt.Errorf("saved layout for this video is unreadable")
		}
		out := map[string]any{
			"layout":         layout,
			"confident":      row.Confident && row.FaceVerified,
			"face_verified":  row.FaceVerified,
			"content_source": "saved",
		}
		if !row.FaceVerified {
			out["note"] = "This saved layout predates face verification and must be checked against stored faces before it can be considered confident."
		}
		if row.UpdatedAt.Valid {
			out["updated_at"] = row.UpdatedAt.Time.UTC().Format(time.RFC3339)
		}
		return jsonResult(out)
	}
}

type clearSourceLayoutArgs struct {
	VideoID string `json:"video_id"`
}

func clearSourceLayout(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *clearSourceLayoutArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *clearSourceLayoutArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWorkspaceVideo(ctx, dbc.Queries(ctx), id); err != nil {
			return nil, nil, err
		}
		deleted, err := dbc.Queries(ctx).ClearStitchSourceLayout(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"video_id": id.String(), "cleared": deleted > 0})
	}
}
