package thumbs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/poster"
)

// ProjectSegment maps a source interval into project time in microseconds.
type ProjectSegment struct {
	VideoID        string `json:"video_id"`
	ProjectStartUS int64  `json:"project_start_us"`
	SourceInUS     int64  `json:"source_in_us"`
	DurationUS     int64  `json:"duration_us"`
}

// SuggestionRequest selects project segments and the maximum ranked frame count.
// Budget, when set, caps the whole scan. Expiry returns the frames already
// scored instead of failing the call.
type SuggestionRequest struct {
	Segments []ProjectSegment `json:"segments"`
	Limit    int              `json:"limit,omitempty"`
	Budget   time.Duration    `json:"-"`
}

// SuggestionAssetSource resolves only media already authorized for this caller.
type SuggestionAssetSource interface {
	Asset(context.Context, string) (frames.Asset, error)
}

// SuggestionFaceSource scores faces in the exact source frame coordinate system.
type SuggestionFaceSource interface {
	Faces(context.Context, string, float64) ([]poster.Face, error)
}

// Suggestion is a project-mapped loudness peak with sampled-frame evidence.
type Suggestion struct {
	VideoID         string  `json:"video_id"`
	ProjectTimeUS   int64   `json:"project_time_us"`
	SourceTime      float64 `json:"source_time"`
	RMS             float64 `json:"rms"`
	AudioScore      float64 `json:"audio_score"`
	FaceScore       float64 `json:"face_score,omitempty"`
	ReactionScore   float64 `json:"reaction_score"`
	ReactionChecked bool    `json:"reaction_checked"`
	Score           float64 `json:"score"`
	FrameRef        string  `json:"frame_ref"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	FaceChecked     bool    `json:"face_checked"`
}

// SuggestionSet is a ranked suggestion list. Partial is true when Budget
// expired before every candidate was scored.
type SuggestionSet struct {
	Suggestions []Suggestion `json:"suggestions"`
	Partial     bool         `json:"partial"`
}

type suggestionCandidate struct {
	segment ProjectSegment
	asset   frames.Asset
	project float64
	source  float64
	rms     float64
}

// SuggestFrames finds loud moments in source media, maps them to project time,
// samples the shared frame cache at 480px, then scores detected face prominence.
// A face-model error is returned. A set Budget returns the frames scored
// before it expired; call SuggestFrameSet to see that flag.
func SuggestFrames(ctx context.Context, request SuggestionRequest, assets SuggestionAssetSource, faces SuggestionFaceSource) ([]Suggestion, error) {
	set, err := SuggestFrameSet(ctx, request, assets, faces)
	if err != nil {
		return nil, err
	}
	if set.Suggestions == nil {
		return []Suggestion{}, nil
	}
	return set.Suggestions, nil
}

// SuggestFrameSet is SuggestFrames plus the partial flag.
func SuggestFrameSet(ctx context.Context, request SuggestionRequest, assets SuggestionAssetSource, faces SuggestionFaceSource) (SuggestionSet, error) {
	if assets == nil {
		return SuggestionSet{}, fmt.Errorf("thumbnail suggestions require an authorized asset source")
	}
	limit := request.Limit
	if limit == 0 {
		limit = 8
	}
	if limit < 1 || limit > 20 {
		return SuggestionSet{}, fmt.Errorf("suggestion limit must be 1–20")
	}
	parent := ctx
	budget := request.Budget
	if budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, budget)
		defer cancel()
	}
	var set SuggestionSet
	// stop reports the caller's own cancellation as an error. A Budget expiry
	// while the caller is still waiting is a partial result.
	stop := func(ranked []Suggestion) (SuggestionSet, error, bool) {
		partial, err := suggestionBudgetStop(parent, ctx, budget)
		if err != nil {
			return SuggestionSet{}, err, true
		}
		if !partial {
			return SuggestionSet{}, nil, false
		}
		set.Suggestions = spaceSuggestions(ranked, limit)
		set.Partial = true
		return set, nil, true
	}
	assetsByID := map[string]frames.Asset{}
	pointsByID := map[string][]frames.RMSPoint{}
	var candidates []suggestionCandidate
	for _, segment := range request.Segments {
		if out, err, done := stop(nil); done {
			return out, err
		}
		if segment.VideoID == "" || segment.ProjectStartUS < 0 || segment.SourceInUS < 0 || segment.DurationUS <= 0 {
			return SuggestionSet{}, fmt.Errorf("invalid project segment for thumbnail suggestions")
		}
		asset, ok := assetsByID[segment.VideoID]
		if !ok {
			var err error
			asset, err = assets.Asset(ctx, segment.VideoID)
			if err != nil {
				if out, stopErr, done := stop(nil); done {
					return out, stopErr
				}
				return SuggestionSet{}, fmt.Errorf("resolve source %s: %w", segment.VideoID, err)
			}
			assetsByID[segment.VideoID] = asset
			points, err := frames.Loudness(ctx, asset)
			if err != nil {
				if out, stopErr, done := stop(nil); done {
					return out, stopErr
				}
				return SuggestionSet{}, fmt.Errorf("analyze source %s: %w", segment.VideoID, err)
			}
			pointsByID[segment.VideoID] = points
		}
		start, end := float64(segment.SourceInUS)/1e6, float64(segment.SourceInUS+segment.DurationUS)/1e6
		if asset.Duration > 0 && start >= asset.Duration {
			continue
		}
		if end > asset.Duration+0.001 {
			end = asset.Duration
		}
		if end <= start {
			continue
		}
		for _, point := range localLoudnessPeaks(pointsByID[segment.VideoID], start, end) {
			source := point.Second + .5
			if source < start || source >= end {
				continue
			}
			project := float64(segment.ProjectStartUS)/1e6 + source - start
			candidates = append(candidates, suggestionCandidate{segment: segment, asset: asset, project: project, source: source, rms: point.RMS})
		}
	}
	if len(candidates) == 0 {
		if out, err, done := stop(nil); done {
			return out, err
		}
		return SuggestionSet{Suggestions: []Suggestion{}}, nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].rms == candidates[j].rms {
			return candidates[i].project < candidates[j].project
		}
		return candidates[i].rms > candidates[j].rms
	})
	selected := make([]suggestionCandidate, 0, limit*2)
	for _, candidate := range candidates {
		far := true
		for _, chosen := range selected {
			if math.Abs(candidate.project-chosen.project) < 18 {
				far = false
				break
			}
		}
		if far {
			selected = append(selected, candidate)
			if len(selected) == limit*2 {
				break
			}
		}
	}
	faces = newSuggestionFaceMemo(faces)
	var ranked []Suggestion
	for _, candidate := range selected {
		if out, err, done := stop(ranked); done {
			return out, err
		}
		nearby, err := nearbyReactionFrames(ctx, candidate)
		if err != nil {
			if out, stopErr, done := stop(ranked); done {
				return out, stopErr
			}
			return SuggestionSet{}, err
		}
		var best *Suggestion
		for _, reaction := range nearby {
			if out, err, done := stop(appendSuggestion(ranked, best)); done {
				return out, err
			}
			framesAtTime, err := frames.Default.Get(ctx, candidate.asset, []float64{reaction.T}, "detail", 480)
			if err != nil {
				if out, stopErr, done := stop(appendSuggestion(ranked, best)); done {
					return out, stopErr
				}
				return SuggestionSet{}, err
			}
			if len(framesAtTime) != 1 || framesAtTime[0].Error != "" {
				if out, stopErr, done := stop(appendSuggestion(ranked, best)); done {
					return out, stopErr
				}
				if len(framesAtTime) == 1 {
					return SuggestionSet{}, fmt.Errorf("sample frame at %.3fs: %s", reaction.T, framesAtTime[0].Error)
				}
				return SuggestionSet{}, fmt.Errorf("shared frame service returned no sample")
			}
			frame := framesAtTime[0]
			audio := rmsAt(pointsByID[candidate.segment.VideoID], reaction.T)
			audioScore := min(1, audio)
			faceScore, faceChecked := 0.0, false
			if faces != nil {
				detections, err := probeSuggestionFaces(ctx, faces, candidate.segment.VideoID, reaction.T)
				if err != nil {
					if out, stopErr, done := stop(appendSuggestion(ranked, best)); done {
						return out, stopErr
					}
					return SuggestionSet{}, errFaceModelDown(err)
				}
				faceChecked = true
				maxArea := 0.0
				for _, face := range detections {
					area := face.W * face.H / (1920.0 * 1080.0)
					if area > maxArea {
						maxArea = area
					}
				}
				faceScore = min(1, math.Sqrt(maxArea)*2+float64(max(0, len(detections)-1))*.08)
			}
			score := .75*audioScore + .25*reaction.Score
			if faceChecked {
				score = .65*audioScore + .2*reaction.Score + .15*faceScore
			}
			project := float64(candidate.segment.ProjectStartUS)/1e6 + reaction.T - float64(candidate.segment.SourceInUS)/1e6
			item := Suggestion{VideoID: candidate.segment.VideoID, ProjectTimeUS: int64(math.Round(project * 1e6)), SourceTime: reaction.T, RMS: audio, AudioScore: audioScore, FaceScore: faceScore, ReactionScore: reaction.Score, ReactionChecked: candidate.asset.File != "", Score: score, FrameRef: frame.Reference, Width: frame.Width, Height: frame.Height, FaceChecked: faceChecked}
			if best == nil || item.Score > best.Score {
				best = &item
			}
		}
		if best != nil {
			ranked = append(ranked, *best)
		}
	}
	set.Suggestions = spaceSuggestions(ranked, limit)
	return set, nil
}

func errFaceModelDown(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("face model is down: %w", err)
}

func suggestionBudgetStop(parent, ctx context.Context, budget time.Duration) (bool, error) {
	if ctx.Err() == nil {
		return false, nil
	}
	if parent.Err() != nil {
		return false, parent.Err()
	}
	if budget > 0 {
		return true, nil
	}
	return false, ctx.Err()
}

func appendSuggestion(ranked []Suggestion, best *Suggestion) []Suggestion {
	if best == nil {
		return ranked
	}
	out := make([]Suggestion, len(ranked)+1)
	copy(out, ranked)
	out[len(ranked)] = *best
	return out
}

func spaceSuggestions(ranked []Suggestion, limit int) []Suggestion {
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Score == ranked[j].Score {
			return ranked[i].ProjectTimeUS < ranked[j].ProjectTimeUS
		}
		return ranked[i].Score > ranked[j].Score
	})
	out := make([]Suggestion, 0, limit)
	for _, candidate := range ranked {
		far := true
		for _, old := range out {
			if math.Abs(float64(candidate.ProjectTimeUS-old.ProjectTimeUS))/1e6 < 20 {
				far = false
				break
			}
		}
		if far {
			out = append(out, candidate)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

const suggestionFaceProbe = 2 * time.Second

type suggestionFaceHit struct {
	faces []poster.Face
	err   error
}

// suggestionFaceMemo caches one call's lookups by video and whole second so
// nearby reaction frames do not each read the stored face index again.
type suggestionFaceMemo struct {
	inner SuggestionFaceSource
	mu    sync.Mutex
	hits  map[string]suggestionFaceHit
}

func newSuggestionFaceMemo(inner SuggestionFaceSource) SuggestionFaceSource {
	if inner == nil {
		return nil
	}
	return &suggestionFaceMemo{inner: inner, hits: map[string]suggestionFaceHit{}}
}

func (m *suggestionFaceMemo) Faces(ctx context.Context, video string, t float64) ([]poster.Face, error) {
	key := fmt.Sprintf("%s@%.0f", video, math.Round(t))
	m.mu.Lock()
	if hit, ok := m.hits[key]; ok {
		m.mu.Unlock()
		return cloneSuggestionFaces(hit.faces), hit.err
	}
	m.mu.Unlock()
	detected, err := m.inner.Faces(ctx, video, t)
	if ctx.Err() != nil {
		return detected, err
	}
	m.mu.Lock()
	if _, ok := m.hits[key]; !ok {
		m.hits[key] = suggestionFaceHit{faces: cloneSuggestionFaces(detected), err: err}
	}
	m.mu.Unlock()
	return detected, err
}

func cloneSuggestionFaces(in []poster.Face) []poster.Face {
	if in == nil {
		return nil
	}
	out := make([]poster.Face, len(in))
	copy(out, in)
	return out
}

// probeSuggestionFaces bounds a stored-face lookup. A lookup that errors or
// never returns is reported as unavailable. The parent context expiring (the
// suggestion budget) is returned as ctx.Err() so it is not treated as a
// missing index.
func probeSuggestionFaces(ctx context.Context, faces SuggestionFaceSource, video string, t float64) ([]poster.Face, error) {
	if faces == nil {
		return nil, errors.New("face detection unavailable")
	}
	wait := suggestionFaceProbe
	clamped := false
	if deadline, ok := ctx.Deadline(); ok {
		if remain := time.Until(deadline); remain < wait {
			wait = remain
			clamped = true
		}
	}
	if wait <= 0 {
		<-ctx.Done()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("face detection unavailable")
	}
	faceCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	type result struct {
		faces []poster.Face
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		detected, err := faces.Faces(faceCtx, video, t)
		ch <- result{detected, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.faces, r.err
	case <-faceCtx.Done():
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// The probe was shortened to the caller's remaining budget.
		// That timeout is the budget, not a dead detector.
		if clamped {
			<-ctx.Done()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		select {
		case r := <-ch:
			return r.faces, r.err
		default:
			return nil, errors.New("face detection unavailable")
		}
	}
}

func nearbyReactionFrames(ctx context.Context, candidate suggestionCandidate) ([]poster.ReactionFrame, error) {
	start, end := candidate.source-1, candidate.source+1
	minT, maxT := float64(candidate.segment.SourceInUS)/1e6, float64(candidate.segment.SourceInUS+candidate.segment.DurationUS)/1e6
	if start < minT {
		start = minT
	}
	if end > maxT {
		end = maxT
	}
	if candidate.asset.File != "" && end > start {
		reaction, err := poster.BestReactionFrames(ctx, poster.Video{ID: candidate.segment.VideoID, Path: candidate.asset.File}, start, end, "")
		if err == nil && len(reaction.Frames) > 0 {
			return reaction.Frames, nil
		}
		if err != nil && !errors.Is(err, poster.ErrNotFound) {
			return nil, fmt.Errorf("score reaction frames: %w", err)
		}
	}
	return []poster.ReactionFrame{{T: candidate.source}}, nil
}

func rmsAt(points []frames.RMSPoint, sourceT float64) float64 {
	second := math.Floor(sourceT)
	for _, point := range points {
		if point.Second == second {
			return point.RMS
		}
	}
	return 0
}

func localLoudnessPeaks(points []frames.RMSPoint, start, end float64) []frames.RMSPoint {
	var peaks []frames.RMSPoint
	best := frames.RMSPoint{RMS: -1}
	for i, point := range points {
		if point.Second+.5 < start || point.Second+.5 >= end {
			continue
		}
		if point.RMS > best.RMS {
			best = point
		}
		previous, next := -1.0, -1.0
		if i > 0 {
			previous = points[i-1].RMS
		}
		if i+1 < len(points) {
			next = points[i+1].RMS
		}
		if point.RMS > previous && point.RMS >= next && point.RMS > .01 {
			peaks = append(peaks, point)
		}
	}
	if len(peaks) == 0 && best.RMS > .01 {
		peaks = append(peaks, best)
	}
	return peaks
}
