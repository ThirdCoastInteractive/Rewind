package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/stitch"
)

func requireActiveSpeakerApplied(report map[string]any) error {
	if applied, _ := report["applied"].(bool); !applied {
		return fmt.Errorf("active_speaker could not be applied (%v; missing crops: %v); resolve speaker turns and named host crops before creating the teaser", report["reason"], report["speakers_without_crop"])
	}
	return nil
}

func attachActiveSpeaker(ctx context.Context, dbc *db.DatabaseConnection, seg *stitch.Segment, layout *stitch.TeaserLayout, minShot float64) (map[string]any, error) {
	if seg == nil {
		return nil, errors.New("segment is missing")
	}
	if dbc == nil {
		return nil, errors.New("database unavailable")
	}
	id, err := parseUUID(seg.VideoID)
	if err != nil {
		return nil, err
	}
	row, err := dbc.Queries(ctx).GetSpeakerTurns(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || row == nil {
		return map[string]any{"applied": false, "speakers_without_crop": []string{}, "reason": "no saved speaker turns"}, nil
	}
	if err != nil {
		return nil, err
	}
	var turns []analysistimeline.Turn
	if err = json.Unmarshal(row.Turns, &turns); err != nil {
		return nil, errors.New("speaker turns are unreadable")
	}
	sourceStart := float64(seg.SourceInUS) / 1e6
	sourceEnd := sourceStart + float64(seg.DurationUS)/1e6
	follow := clipSpeakerTurns(turns, sourceStart, sourceEnd)
	if len(follow) == 0 {
		return map[string]any{"applied": false, "speakers_without_crop": []string{}, "reason": "no saved speaker turns in this range"}, nil
	}
	crops, shots, missing, err := stitch.ActiveSpeakerShots(layout, follow, minShot)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		saved, ok, savedErr := confidentSourceLayout(ctx, dbc, id)
		if savedErr != nil {
			return nil, savedErr
		}
		if ok {
			altCrops, altShots, altMissing, altErr := stitch.ActiveSpeakerShots(&saved, follow, minShot)
			if altErr != nil {
				return nil, altErr
			}
			if len(altMissing) == 0 {
				crops, shots, missing = altCrops, altShots, nil
			}
		}
	}
	if len(missing) > 0 {
		return map[string]any{"applied": false, "speakers_without_crop": missing}, nil
	}
	seg.Crops = crops
	seg.Shots = shots
	return map[string]any{"applied": true, "shots": len(shots)}, nil
}

func clipSpeakerTurns(turns []analysistimeline.Turn, sourceStart, sourceEnd float64) []stitch.FollowTurn {
	dur := sourceEnd - sourceStart
	follow := make([]stitch.FollowTurn, 0)
	for _, turn := range turns {
		speaker := strings.TrimSpace(turn.Speaker)
		if speaker == "" || turn.End <= sourceStart || turn.Start >= sourceEnd {
			continue
		}
		start := turn.Start - sourceStart
		end := turn.End - sourceStart
		if start < 0 {
			start = 0
		}
		if end > dur {
			end = dur
		}
		if end <= start {
			continue
		}
		follow = append(follow, stitch.FollowTurn{Start: start, End: end, Speaker: speaker})
	}
	return follow
}

func speakerStateForCheck(ctx context.Context, dbc *db.DatabaseConnection, videoID string, cache map[string]speakeridentity.State) (speakeridentity.State, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" || dbc == nil {
		return speakeridentity.State{Identities: map[string]speakeridentity.Identity{}}, nil
	}
	if state, ok := cache[videoID]; ok {
		return state, nil
	}
	id, err := parseUUID(videoID)
	if err != nil {
		state := speakeridentity.State{Identities: map[string]speakeridentity.Identity{}}
		cache[videoID] = state
		return state, nil
	}
	state, err := speakeridentity.LoadForTranscript(ctx, dbc.Queries(ctx), id)
	if errors.Is(err, pgx.ErrNoRows) {
		state = speakeridentity.State{Identities: map[string]speakeridentity.Identity{}}
		err = nil
	}
	if err != nil {
		return speakeridentity.State{}, err
	}
	cache[videoID] = state
	return state, nil
}

func staticBottomSpeakerIssue(seg stitch.Segment, turns []analysistimeline.Turn, identities map[string]speakeridentity.Identity) (map[string]any, bool) {
	if seg.Layout == nil {
		return nil, false
	}
	if seg.Layout.Mode != stitch.TeaserLayoutTwoSpeakers && seg.Layout.Mode != stitch.TeaserLayoutScreenHosts {
		return nil, false
	}
	if float64(seg.DurationUS)/1e6 <= 3 {
		return nil, false
	}
	start := float64(seg.SourceInUS) / 1e6
	end := start + float64(seg.DurationUS)/1e6
	groupSpeech := map[string]float64{}
	groupCrops := map[string]map[string]float64{}
	groupResolved := map[string]bool{}
	totalSpeech := 0.0
	cropWindowSeconds := map[string]float64{}
	// Bottom keys seen while the panes were one shared rect. A distinct stack
	// or cam_top_pip keeps those crops on purpose and cannot raise this warning.
	staticCropEligible := map[string]bool{}
	runCrop := ""
	runStart, runEnd := 0.0, 0.0
	boundaries := []float64{start, end}
	for _, key := range seg.Layout.Keyframes {
		at := start + key.At
		if at > start && at < end {
			boundaries = append(boundaries, at)
		}
	}
	clipStart := float64(seg.ClipStartUS) / 1e6
	if clipStart == 0 {
		clipStart = start
	}
	for _, shot := range seg.Shots {
		for _, at := range []float64{clipStart + shot.Start, clipStart + shot.End} {
			if at > start && at < end {
				boundaries = append(boundaries, at)
			}
		}
	}
	for _, turn := range turns {
		if strings.TrimSpace(turn.Speaker) == "" || turn.Start >= end || turn.End <= start {
			continue
		}
		if turn.Start > start && turn.Start < end {
			boundaries = append(boundaries, turn.Start)
		}
		if turn.End > start && turn.End < end {
			boundaries = append(boundaries, turn.End)
		}
	}
	sort.Float64s(boundaries)
	windows := boundaries[:0]
	for _, at := range boundaries {
		if len(windows) == 0 || at > windows[len(windows)-1] {
			windows = append(windows, at)
		}
	}
	for i := 0; i+1 < len(windows); i++ {
		windowStart, windowEnd := windows[i], windows[i+1]
		if windowEnd <= windowStart {
			continue
		}
		mid := (windowStart + windowEnd) / 2
		cropKey := bottomCropAt(seg, mid, start, clipStart)
		if cropKey != "" && cropKey == runCrop && math.Abs(runEnd-windowStart) < 0.000001 {
			runEnd = windowEnd
		} else {
			if runCrop != "" {
				recordLongestCropWindow(cropWindowSeconds, runCrop, runEnd-runStart)
			}
			runCrop, runStart, runEnd = cropKey, windowStart, windowEnd
		}
		if cropKey == "" {
			continue
		}
		if !distinctStackedPanes(seg, mid, start) {
			staticCropEligible[cropKey] = true
		}
		for _, turn := range turns {
			lo, hi := math.Max(windowStart, turn.Start), math.Min(windowEnd, turn.End)
			if hi <= lo || hi-lo < 0.01 {
				continue
			}
			label := strings.TrimSpace(turn.Speaker)
			if label == "" {
				continue
			}
			identity := identities[label]
			group, resolved := speakerCheckGroup(label, identity)
			seconds := hi - lo
			groupSpeech[group] += seconds
			groupResolved[group] = resolved
			if groupCrops[group] == nil {
				groupCrops[group] = map[string]float64{}
			}
			groupCrops[group][cropKey] += seconds
			totalSpeech += seconds
		}
	}
	if runCrop != "" {
		recordLongestCropWindow(cropWindowSeconds, runCrop, runEnd-runStart)
	}
	if totalSpeech <= 0 {
		return nil, false
	}
	qualified := make([]string, 0, len(groupSpeech))
	for group, seconds := range groupSpeech {
		if seconds >= 1 && seconds/totalSpeech >= 0.15 {
			qualified = append(qualified, group)
		}
	}
	if len(qualified) < 2 {
		return nil, false
	}
	sort.Strings(qualified)
	var hintIssue map[string]any
	// Flag only when each speaker spends a majority of their speaking time
	// on the same bottom geometry. Ties are resolved lexically for repeatable
	// previews, and identity severity is evaluated for the offending pair.
	for i, a := range qualified {
		for _, b := range qualified[i+1:] {
			ac, ap := dominantCrop(groupCrops[a], groupSpeech[a])
			bc, bp := dominantCrop(groupCrops[b], groupSpeech[b])
			if ac == "" || ac != bc || ap <= 0.5 || bp <= 0.5 || cropWindowSeconds[ac] <= 3 || !staticCropEligible[ac] {
				continue
			}
			severity := "warning"
			if !groupResolved[a] || !groupResolved[b] {
				severity = "hint"
			}
			issue := map[string]any{
				"kind":       "speaker",
				"severity":   severity,
				"segment_id": seg.ID,
				"message":    "The bottom pane stays on one crop while more than one speaker is speaking.",
				"action":     "Name a crop for each speaker and create the teaser with bottom active_speaker.",
			}
			if severity == "warning" {
				return issue, true
			}
			if hintIssue == nil {
				hintIssue = issue
			}
		}
	}
	if hintIssue != nil {
		return hintIssue, true
	}
	return nil, false
}

func speakerCheckGroup(label string, identity speakeridentity.Identity) (string, bool) {
	if personID := strings.TrimSpace(identity.PersonID); personID != "" {
		return "person:" + strings.ToLower(personID), true
	}
	if display := strings.TrimSpace(identity.DisplayName); display != "" && !strings.EqualFold(display, label) {
		return "display:" + strings.ToLower(display), true
	}
	return "raw:" + strings.ToLower(label), false
}

func bottomCropAt(seg stitch.Segment, sourceTime, segmentStart, clipStart float64) string {
	if len(seg.Shots) > 0 {
		clipTime := sourceTime - clipStart
		for _, shot := range seg.Shots {
			if clipTime >= shot.Start && clipTime < shot.End {
				for _, crop := range seg.Crops {
					if crop.ID == shot.CropID {
						return cropGeometry(crop.X, crop.Y, crop.Width, crop.Height)
					}
				}
				return ""
			}
		}
		return ""
	}
	if seg.Layout == nil {
		return ""
	}
	crops := seg.Layout.Crops
	for _, key := range seg.Layout.Keyframes {
		if sourceTime >= segmentStart+key.At {
			crops = key.Crops
		}
	}
	indices := []int{1}
	if seg.Layout.Mode == stitch.TeaserLayoutScreenHosts {
		indices = []int{1, 2}
	}
	var parts []string
	for _, index := range indices {
		if index >= len(crops) {
			return ""
		}
		crop := crops[index]
		parts = append(parts, cropRect(crop))
	}
	return strings.Join(parts, ";")
}

// distinctStackedPanes reports an intentional stack at sourceTime: cam_top_pip,
// or pane crops that are not the same rect. Shots replace the stack, so a
// stuck shot crop can still warn.
func distinctStackedPanes(seg stitch.Segment, sourceTime, segmentStart float64) bool {
	if seg.Layout == nil || len(seg.Shots) > 0 {
		return false
	}
	split, crops := layoutArrangementAt(seg.Layout, sourceTime, segmentStart)
	if split == "cam_top_pip" {
		return true
	}
	return distinctPaneCrops(seg.Layout.Mode, crops)
}

func layoutArrangementAt(layout *stitch.TeaserLayout, sourceTime, segmentStart float64) (string, []stitch.TeaserCrop) {
	split := layout.Split
	crops := layout.Crops
	for _, key := range layout.Keyframes {
		if sourceTime < segmentStart+key.At {
			continue
		}
		crops = key.Crops
		if key.Split != "" {
			split = key.Split
		}
	}
	return split, crops
}

func distinctPaneCrops(mode string, crops []stitch.TeaserCrop) bool {
	panes := paneCrops(mode, crops)
	if len(panes) < 2 {
		return false
	}
	first := cropRect(panes[0])
	for _, pane := range panes[1:] {
		if cropRect(pane) != first {
			return true
		}
	}
	return false
}

func paneCrops(mode string, crops []stitch.TeaserCrop) []stitch.TeaserCrop {
	switch mode {
	case stitch.TeaserLayoutTwoSpeakers:
		if len(crops) >= 2 {
			return crops[:2]
		}
	case stitch.TeaserLayoutScreenHosts:
		if len(crops) >= 3 {
			return crops[:3]
		}
	}
	return nil
}

func cropRect(c stitch.TeaserCrop) string {
	return cropGeometry(c.X, c.Y, c.Width, c.Height)
}

func cropGeometry(x, y, width, height float64) string {
	return fmt.Sprintf("%.6f,%.6f,%.6f,%.6f", x, y, width, height)
}

func recordLongestCropWindow(windows map[string]float64, crop string, duration float64) {
	if duration > windows[crop] {
		windows[crop] = duration
	}
}

func dominantCrop(crops map[string]float64, total float64) (string, float64) {
	best := ""
	bestSeconds := 0.0
	for crop, seconds := range crops {
		if seconds > bestSeconds || (seconds == bestSeconds && crop < best) {
			best, bestSeconds = crop, seconds
		}
	}
	if total <= 0 {
		return best, 0
	}
	return best, bestSeconds / total
}

func teaserLayoutUpscaleIssues(seg stitch.Segment, sourceWidth, sourceHeight, canvasWidth, canvasHeight int) []map[string]any {
	if seg.Layout == nil || seg.Layout.Mode != stitch.TeaserLayoutTwoSpeakers || sourceWidth <= 0 || sourceHeight <= 0 || canvasWidth <= 0 || canvasHeight <= 0 {
		return nil
	}
	configs := []struct {
		at    *float64
		split string
		crops []stitch.TeaserCrop
	}{{split: seg.Layout.Split, crops: seg.Layout.Crops}}
	for i := range seg.Layout.Keyframes {
		key := &seg.Layout.Keyframes[i]
		split := key.Split
		if split == "" {
			split = seg.Layout.Split
		}
		configs = append(configs, struct {
			at    *float64
			split string
			crops []stitch.TeaserCrop
		}{at: &key.At, split: split, crops: key.Crops})
	}
	seen := map[string]bool{}
	var issues []map[string]any
	for _, config := range configs {
		if len(config.crops) != 2 {
			continue
		}
		split := config.split
		if split == "cam_top_pip" {
			resolved, err := stitch.CamTopPIPSplit(config.crops[0], sourceWidth, sourceHeight, canvasWidth, canvasHeight)
			if err != nil {
				continue
			}
			split = resolved
		}
		normalized, err := stitch.NormalizeTeaserSplit(split)
		if err != nil {
			continue
		}
		if normalized == "" {
			normalized = "50/50"
		}
		parts := strings.Split(normalized, "/")
		if len(parts) != 2 {
			continue
		}
		topPercent, _ := strconv.ParseFloat(parts[0], 64)
		topHeight := int(math.Round(float64(canvasHeight) * topPercent / 100))
		if topHeight%2 != 0 {
			topHeight--
		}
		paneHeights := []int{topHeight, canvasHeight - topHeight}
		for i, crop := range config.crops {
			factor, cropWidth, cropHeight, err := stitch.CropUpscaleFactor(crop, sourceWidth, sourceHeight, canvasWidth, paneHeights[i], seg.Layout.Fit)
			if err != nil || factor <= 2 {
				continue
			}
			key := fmt.Sprintf("%d:%d:%d:%d:%s", cropWidth, cropHeight, canvasWidth, paneHeights[i], crop.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			label := strings.TrimSpace(crop.Name)
			if label == "" {
				label = fmt.Sprintf("%d", i+1)
			}
			message := fmt.Sprintf("pane %s is upscaled %.1f×; source crop %d×%d, output pane %d×%d", label, factor, cropWidth, cropHeight, canvasWidth, paneHeights[i])
			issue := map[string]any{
				"kind": "media", "severity": "warning", "segment_id": seg.ID,
				"pane": label, "source_crop_width": cropWidth, "source_crop_height": cropHeight,
				"output_pane_width": canvasWidth, "output_pane_height": paneHeights[i],
				"upscale_factor": math.Round(factor*10) / 10, "message": message,
				"action": "Choose a larger source crop or reduce the pane size; the renderer already uses original media.",
			}
			if config.at != nil {
				issue["keyframe_at"] = *config.at
			}
			issues = append(issues, issue)
		}
	}
	return issues
}
