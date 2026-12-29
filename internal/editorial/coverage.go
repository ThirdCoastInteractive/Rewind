package editorial

import (
	"encoding/json"
	"errors"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/stitch"
)

type Interval struct {
	Start int64 `json:"start_us"`
	End   int64 `json:"end_us"`
}

func length(x []Interval) int64 {
	var n int64
	for _, v := range x {
		n += v.End - v.Start
	}
	return n
}

// Sweep half-open bounds once. A repeated triple overlap contributes once.
func intervals(duration int64, a, b []Interval, include func(int, int) bool) []Interval {
	edges := map[int64][2]int{0: {}, duration: {}}
	for lane, xs := range [][]Interval{a, b} {
		for _, x := range xs {
			l, h := max(x.Start, 0), min(duration, x.End)
			if h <= l {
				continue
			}
			v := edges[l]
			v[lane]++
			edges[l] = v
			v = edges[h]
			v[lane]--
			edges[h] = v
		}
	}
	points := make([]int64, 0, len(edges))
	for t := range edges {
		points = append(points, t)
	}
	sort.Slice(points, func(i, j int) bool { return points[i] < points[j] })
	var m, n int
	res := []Interval{}
	prev := int64(0)
	for _, t := range points {
		if t > prev && include(m, n) {
			if len(res) > 0 && res[len(res)-1].End == prev {
				res[len(res)-1].End = t
			} else {
				res = append(res, Interval{prev, t})
			}
		}
		m += edges[t][0]
		n += edges[t][1]
		prev = t
	}
	return res
}
func union(d int64, x []Interval) []Interval {
	return intervals(d, x, nil, func(a, b int) bool { return a > 0 })
}
func measure(d int64, long, short, breaks, byProject []Interval) M {
	all := append(append([]Interval{}, long...), short...)
	kept := intervals(d, all, breaks, func(a, b int) bool { return a > 0 && b == 0 })
	gaps := intervals(d, all, breaks, func(a, b int) bool { return a == 0 && b == 0 })
	eligible := d - length(union(d, breaks))
	out := M{"duration_us": d, "eligible_us": eligible, "unique_us": length(kept), "longform": union(d, long), "shortform": union(d, short), "longform_us": length(union(d, long)), "shortform_us": length(union(d, short)), "combined": union(d, all), "breaks": union(d, breaks), "uncovered": gaps, "uncovered_us": length(gaps), "repeated": intervals(d, byProject, nil, func(a, b int) bool { return a > 1 }), "break_collisions": intervals(d, all, breaks, func(a, b int) bool { return a*b > 0 })}
	if eligible > 0 {
		out["percent"] = 100 * float64(length(kept)) / float64(eligible)
	}
	out["combined_us"] = length(out["combined"].([]Interval))
	out["across_projects"] = out["repeated"]
	out["repeated"] = intervals(d, all, nil, func(a, b int) bool { return a > 1 })
	out["repeated_us"] = length(out["repeated"].([]Interval))
	out["break_overlap_us"] = length(out["break_collisions"].([]Interval))
	out["eligible_combined"] = kept
	return out
}
func (r *request) coverage() (M, error) {
	if r.op == "get_coverage_gap_context" {
		if len(r.Ranges) == 0 {
			return nil, errors.New("provide a gap interval")
		}
		g := r.Ranges[0]
		if g.Video == "" {
			g.Video = r.Video
		}
		if g.End <= g.Start || g.Start < 0 || !id(g.Video).Valid || (r.Video != "" && r.Video != g.Video) {
			return nil, errors.New("invalid interval")
		}
		source, e := r.source(g.Video)
		if e != nil {
			return nil, e
		}
		if source.DurationSeconds != nil && *source.DurationSeconds > 0 && g.End > int64(*source.DurationSeconds)*1e6 {
			return nil, errors.New("gap is outside this recording")
		}
		topics, e := r.list(`SELECT jsonb_build_object('id',id,'title',title,'summary',left(summary,500),'topics',topics,'entities',entities,'start_us',round(start_ts*1e6),'end_us',round(end_ts*1e6),'evidence',transcript_cue_evidence) FROM context_windows WHERE video_id=$1 AND NOT stale AND start_ts<$3 AND end_ts>$2 ORDER BY start_ts,id LIMIT $4 OFFSET $5`, id(g.Video), float64(g.Start)/1e6, float64(g.End)/1e6, r.Limit, r.Offset)
		if e != nil {
			return nil, e
		}
		t, e := r.media("get_transcript", M{"id": g.Video, "start": float64(g.Start) / 1e6, "end": float64(min(g.End, g.Start+300e6)) / 1e6})
		out := M{"range": g, "topics": topics, "transcript": t, "web_path": "/videos/" + g.Video}
		if e != nil {
			out["transcript_status"] = "unchecked"
		}
		frames, e := r.media("get_video_frames", M{"video_id": g.Video, "timestamps_seconds": []float64{float64(g.Start) / 1e6, float64(g.Start+g.End) / 2e6}, "max_width": 320})
		if e != nil {
			out["frames_status"] = "unchecked"
		} else {
			out["frames"] = frames
		}
		return out, nil
	}
	report, e := r.report(r.Projects, nil)
	if e != nil {
		return nil, e
	}
	if r.op == "compare_episode_coverage" {
		if len(r.Compare) == 0 && len(r.Revisions) == 0 {
			return nil, errors.New("provide compare_project_ids or revisions")
		}
		ids := r.Compare
		if len(ids) == 0 {
			ids = r.Projects
		}
		before, e := r.report(ids, r.Revisions)
		if e != nil {
			return nil, e
		}
		report["before"] = before
		report["delta_us"] = report["unique_us"].(int64) - before["unique_us"].(int64)
		a, b := report["eligible_combined"].([]Interval), before["eligible_combined"].([]Interval)
		report["added"] = intervals(report["duration_us"].(int64), a, b, func(m, n int) bool { return m > 0 && n == 0 })
		report["removed"] = intervals(report["duration_us"].(int64), a, b, func(m, n int) bool { return n > 0 && m == 0 })
	}
	return report, nil
}
func (r *request) report(ids []string, versions map[string]int64) (M, error) {
	vid := id(r.Video)
	v, e := r.source(r.Video)
	if e != nil {
		return nil, e
	}
	if v.DurationSeconds == nil || *v.DurationSeconds <= 0 {
		return nil, errors.New("episode duration unavailable, finish ingest first")
	}
	d := int64(*v.DurationSeconds) * 1000000
	zones, e := r.q.ListProcessingDeadzones(r, vid)
	if e != nil {
		return nil, e
	}
	var breaks, long, short, perProject, extras, rejected []Interval
	for _, z := range zones {
		breaks = append(breaks, Interval{int64(math.Round(z.StartSeconds * 1e6)), int64(math.Round(z.EndSeconds * 1e6))})
	}
	requested := append([]string{}, ids...)
	for project := range versions {
		if !id(project).Valid {
			return nil, Missing
		}
		requested = append(requested, project)
	}
	// The direct-source index omits nested exports, some legacy documents,
	// extra tracks, and material removed since an older requested revision.
	projects, e := r.list(`SELECT jsonb_build_object('id',p.id,'title',p.title,'revision',p.revision,'parent_project_id',p.parent_project_id,'review_status',p.review_status) FROM stitch_projects p WHERE
	(EXISTS(SELECT FROM stitch_source_coverage sc WHERE sc.project_id=p.id AND sc.video_id=$1)
	 OR p.document @? '$.segments[*] ? (@.type=="stitch")' OR p.document ? 'tracks'
	 OR p.id::text=ANY($4::text[]) OR ($3::uuid IS NOT NULL))
	 AND `+accessSQL+` AND p.archived_at IS NULL AND p.review_status<>'dropped' AND ($3::uuid IS NULL OR EXISTS (SELECT FROM editorial_deliverables d WHERE d.job_id=$3 AND d.project_id=p.id)) ORDER BY p.created_at,p.id`, vid, r.User, id(r.Job), requested)
	if e != nil {
		return nil, e
	}
	unknown := []string{}
	segments := []M{}
	within := M{}
	selected := []M{}
	projectSpans := map[string][]Interval{}
	cache := map[string]*frozenTimeline{}
	var intentional []Interval
	var unresolved []M
	for _, p := range projects {
		project := str(p["id"])
		if len(ids) > 0 && !contains(ids, project) {
			continue
		}
		var raw []byte
		if ver, ok := versions[project]; ok && ver != int64(p["revision"].(float64)) {
			e = r.row("SELECT after_document FROM stitch_edits WHERE project_id=$1 AND revision=$2 UNION ALL SELECT before_document FROM stitch_edits WHERE project_id=$1 AND revision=$2+1 LIMIT 1", id(project), ver).Scan(&raw)
			p["revision"] = ver
		} else {
			e = r.row("SELECT document FROM stitch_projects WHERE id=$1 AND revision=$2", id(project), int64(p["revision"].(float64))).Scan(&raw)
		}
		if e != nil {
			return nil, Conflict
		}
		var doc stitch.Document
		if len(raw) == 0 || string(raw) == "null" {
			if old, err := r.q.GetStitchProject(r, id(project)); err == nil {
				if converted, err := stitch.FromLegacy(old.Title, old.Format, old.Quality, old.Segments, old.GlobalFilters); err == nil {
					raw = data(converted)
				}
			}
		}
		if json.Unmarshal(raw, &doc) != nil || len(doc.Segments) == 0 {
			unknown = append(unknown, project)
			continue
		}
		tl, e := stitch.ProjectTimeline(doc, nil)
		if e != nil {
			unknown = append(unknown, project)
			continue
		}
		w := sourceWalk{r: r, duration: d, project: project, cache: cache, budget: 100000}
		if e := w.walk(tl, Interval{0, tl.DurationUS}, 0, 1, "", 0); e != nil {
			return nil, e
		}
		spans := w.spans
		for _, m := range w.unresolved {
			unknown = append(unknown, project+"/"+str(m["segment_id"]))
		}
		unresolved = append(unresolved, w.unresolved...)
		if len(spans) == 0 && len(ids) == 0 && len(w.unresolved) == 0 {
			continue
		}
		extras = append(extras, w.extra...)
		segments = append(segments, w.segments...)
		merged := union(d, spans)
		projectSpans[project] = merged
		selected = append(selected, p)
		p["repeated"] = intervals(d, spans, nil, func(a, b int) bool { return a > 1 })
		within[project] = length(spans) - length(merged)
		perProject = append(perProject, merged...)
		p["duration_us"] = tl.DurationUS
		p["ranges"] = merged
		if doc.Height > doc.Width {
			p["format"] = "shortform"
			short = append(short, spans...)
		} else {
			p["format"] = "longform"
			long = append(long, spans...)
		}
	}
	for _, p := range selected {
		if parent := str(p["parent_project_id"]); parent != "" && p["format"] == "shortform" {
			shared := intervals(d, projectSpans[str(p["id"])], projectSpans[parent], func(a, b int) bool { return a > 0 && b > 0 })
			p["parent_reuse"] = shared
			intentional = append(intentional, shared...)
		}
	}
	if r.Job != "" {
		rows, e := r.list(`SELECT s||jsonb_build_object('state',c.state,'project_id',c.project_id) FROM editorial_candidates c CROSS JOIN LATERAL jsonb_array_elements(c.ranges) s WHERE c.job_id=$1 AND (state='rejected' OR s->>'role'='teaser') AND s->>'video_id'=$2`, id(r.Job), r.Video)
		if e != nil {
			return nil, e
		}
		for _, m := range rows {
			var g Interval
			if json.Unmarshal(data(m), &g) != nil {
				continue
			}
			if str(m["state"]) == "rejected" {
				rejected = append(rejected, g)
			} else if used := projectSpans[str(m["project_id"])]; len(used) > 0 {
				intentional = append(intentional, intervals(d, used, []Interval{g}, func(a, b int) bool { return a*b > 0 })...)
			}
		}
	}
	out := measure(d, long, short, breaks, perProject)
	out["projects"] = selected
	out["teaser_reuse"] = intervals(d, intentional, out["repeated"].([]Interval), func(a, b int) bool { return a*b > 0 })
	out["unresolved_mappings"] = unresolved
	out["partial"] = len(unknown) > 0
	out["segments"] = segments
	out["video_id"] = r.Video
	out["unresolved"] = unknown
	out["within_project_repeats_us"] = within
	out["extra_tracks"] = union(d, extras)
	out["rejected"] = union(d, rejected)
	topics, e := r.list(`SELECT jsonb_build_object('id',id,'title',title,'start_us',round(start_ts*1e6),'end_us',round(end_ts*1e6),'summary',left(summary,300)) FROM context_windows WHERE video_id=$1 AND NOT stale ORDER BY start_ts LIMIT $2 OFFSET $3`, vid, r.Limit, r.Offset)
	out["topics"] = topics
	if e != nil {
		return nil, e
	}
	gaps := out["uncovered"].([]Interval)
	lo := min(r.Offset, len(gaps))
	hi := min(lo+r.Limit, len(gaps))
	gapRows, e := r.list(`SELECT jsonb_build_object('start_us',g.start_us,'end_us',g.end_us,'topics',coalesce((SELECT jsonb_agg(row_to_json(z)) FROM (SELECT id,title,topics,left(summary,300) AS summary,jsonb_array_length(CASE WHEN jsonb_typeof(transcript_cue_evidence)='array' THEN transcript_cue_evidence ELSE '[]'::jsonb END) AS cue_count FROM context_windows WHERE video_id=$1 AND NOT stale AND start_ts<g.end_us/1000000.0 AND end_ts>g.start_us/1000000.0 ORDER BY start_ts,id LIMIT 8) z),'[]'::jsonb)) FROM jsonb_to_recordset($2) g(start_us bigint,end_us bigint) ORDER BY g.start_us`, vid, data(gaps[lo:hi]))
	out["gaps"] = gapRows
	return out, e
}

type frozenTimeline struct {
	timeline stitch.Timeline
	window   Interval
}
type sourceWalk struct {
	r                    *request
	project              string
	duration             int64
	cache                map[string]*frozenTimeline
	spans, extra         []Interval
	segments, unresolved []M
	budget               int
}

// Resolve immutable export snapshots only. Following a live project instead
// would rewrite historical coverage after an unrelated edit.
func (w *sourceWalk) nested(key string) (*frozenTimeline, error) {
	if t, ok := w.cache[key]; ok {
		return t, nil
	}
	w.cache[key] = nil
	var raw []byte
	var start, end int64
	e := w.r.row(`SELECT document_snapshot-'fonts'-'assets',COALESCE(range_start_us,0),COALESCE(range_end_us,0)
		FROM stitch_jobs j LEFT JOIN stitch_projects p ON p.id=j.project_id
		WHERE j.id=$1 AND ((j.project_id IS NULL AND j.created_by=$2) OR `+accessSQL+`)`, id(key), w.r.User).Scan(&raw, &start, &end)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var frozen stitch.RenderSnapshot
	if json.Unmarshal(raw, &frozen) != nil {
		return nil, nil
	}
	t := frozen.Timeline
	if t.DurationUS <= 0 || len(t.Segments) == 0 {
		t, e = stitch.ProjectTimeline(frozen.Document, nil)
		if e != nil || len(t.Segments) == 0 {
			return nil, nil
		}
	}
	if frozen.Options.Scope == "range" {
		start, end = frozen.Options.StartUS, frozen.Options.EndUS
	}
	if end == 0 {
		end = t.DurationUS
	}
	if start < 0 || end <= start || end > t.DurationUS {
		return nil, nil
	}
	w.cache[key] = &frozenTimeline{t, Interval{start, end}}
	return w.cache[key], nil
}

// A window in a nested export maps to a window on its parent. rate expresses
// how many microseconds on this timeline play in one project microsecond.
func (w *sourceWalk) walk(t stitch.Timeline, window Interval, origin int64, rate float64, path string, depth int) error {
	projectTime := func(t int64) int64 { return origin + int64(math.Round(float64(t-window.Start)/rate)) }
	unknown := func(key string, a, b int64, why string) {
		w.unresolved = append(w.unresolved, M{"project_id": w.project, "segment_id": path + key, "project_start_us": projectTime(a), "project_end_us": projectTime(b), "reason": why})
	}
	add := func(key, video string, a, b, lo, hi int64, extra bool) {
		if video == "" {
			unknown(key, lo, hi, "source identity unavailable")
			return
		}
		if video != w.r.Video {
			return
		}
		if a < 0 || b > w.duration+999999 || b <= a {
			unknown(key, lo, hi, "outside the source duration")
		}
		span := Interval{max(a, 0), min(b, w.duration)}
		if span.End <= span.Start {
			return
		}
		w.spans = append(w.spans, span)
		if extra {
			w.extra = append(w.extra, span)
		}
		w.segments = append(w.segments, M{"project_id": w.project, "segment_id": path + key, "start_us": span.Start, "end_us": span.End, "project_start_us": projectTime(lo), "project_end_us": projectTime(hi), "extra_track": extra, "nested": depth > 0})
	}
	for _, s := range t.Segments {
		w.budget--
		if w.budget < 0 {
			unknown(s.ID, window.Start, window.End, "mapping limit reached")
			return nil
		}
		if s.Type == "title" || s.Type == "gap" {
			continue
		}
		lo, hi := max(window.Start, s.StartUS), min(window.End, s.EndUS)
		if hi <= lo {
			continue
		}
		scale := s.SourceRate
		if scale <= 0 {
			scale = 1
		}
		a := s.SourceInUS + int64(math.Round(float64(lo-s.StartUS)*scale))
		b := s.SourceInUS + int64(math.Round(float64(hi-s.StartUS)*scale))
		if s.ExportJobID == "" && s.Type != "stitch" {
			add(s.ID, s.VideoID, a, b, lo, hi, false)
			continue
		}
		if depth >= 8 {
			unknown(s.ID, lo, hi, "nested depth limit reached")
			continue
		}
		child, e := w.nested(s.ExportJobID)
		if e != nil {
			return e
		}
		if child == nil {
			unknown(s.ID, lo, hi, "inaccessible export or missing snapshot")
			continue
		}
		a += child.window.Start
		b += child.window.Start
		if a < child.window.Start || b > child.window.End {
			unknown(s.ID, lo, hi, "outside the nested export")
		}
		b = min(b, child.window.End)
		if b <= a {
			continue
		}
		if e = w.walk(child.timeline, Interval{a, b}, projectTime(lo), rate*scale, path+s.ID+"/", depth+1); e != nil {
			return e
		}
	}
	for _, track := range t.Tracks {
		if !track.Shown && !track.Heard {
			continue
		}
		for _, c := range track.Clips {
			w.budget--
			if w.budget < 0 {
				unknown(c.ID, window.Start, window.End, "mapping limit reached")
				return nil
			}
			lo, hi := max(c.StartUS, window.Start), min(c.EndUS, window.End)
			if hi <= lo {
				continue
			}
			a := c.SourceInUS + (lo - c.StartUS)
			add(track.ID+"/"+c.ID, c.VideoID, a, a+hi-lo, lo, hi, true)
		}
	}
	return nil
}
