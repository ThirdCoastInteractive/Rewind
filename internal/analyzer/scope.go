package analyzer

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Count states. The last complete snapshot stays in the count fields.
// Recounting and failed describe the job; they do not replace those fields.
const (
	CountCurrent    = "current"
	CountRecounting = "recounting"
	CountFailed     = "failed"
	CountNever      = "never_run"
)

// TranscriptSources splits transcripts that came from platform captions
// from transcripts written by local transcription.
type TranscriptSources struct {
	Captions int64 `json:"captions"`
	Local    int64 `json:"local"`
}

// MonthPoint is one upload month. Uploads is the count, not just the key.
// View fields are lifetime views of videos uploaded that month.
type MonthPoint struct {
	Month        string
	Uploads      int64
	LongViews    int64
	ShortViews   int64
	LongLikes    int64
	ShortLikes   int64
	LongSeconds  int64
	ShortSeconds int64
	LongDurN     int
	ShortDurN    int
	LongUploads  int64
	ShortUploads int64
	HasViews     bool
}

// ScopeRow is one stored channel_analyzer row. A row counts only when Refreshed
// is set. That is the last complete snapshot. An in-progress job must not
// clear Refreshed or write zeros over these fields.
type ScopeRow struct {
	FileCount       int64
	CatalogCount    int64
	TranscriptCount int64
	ChatCount       int64
	Sources         TranscriptSources
	Refreshed       bool
	RefreshedAt     time.Time
	Dirty           bool
	DirtyAt         time.Time
	Uploads         []byte
	Autopsy         []byte
}

// ScopeOptions is the rest of the snapshot that is not on the rollup row.
// Channels is the scope size. FeedsKnown distinguishes "catalog never indexed"
// from a channel whose videos are all archived files.
type ScopeOptions struct {
	Channels     int
	FeedsIndexed int
	FeedsTotal   int
	FeedsKnown   bool
}

// ScopeCounts is the one snapshot the analyzer, the creator stat strip,
// the coverage card, and the creator charts read.
type ScopeCounts struct {
	Videos               int64
	Files                int64
	Transcripts          int64
	Sources              TranscriptSources
	Chat                 int64
	CatalogFeedsIndexed  int64
	CatalogFeedsTotal    int64
	CatalogNeverIndexed  bool
	FeedsKnown           bool
	Months               []MonthPoint
	SnapshotAt           time.Time
	State                string
	ProgressDone         int
	ProgressTotal        int
	StartedAt            time.Time
	FailReason           string
	HasComplete          bool
	VideosInScope        int64
	VideosWithTranscript int64
	CompleteChannels     int
	ChannelTotal         int
}

type countJob struct {
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	StartedAt time.Time `json:"started_at"`
	Done      int       `json:"done"`
	Total     int       `json:"total"`
}

// Counts sums the last complete rows. Rows that have never finished are not
// added in as zeros. Dirty and failed jobs change State only.
func Counts(rows []ScopeRow, opt ScopeOptions) ScopeCounts {
	channels := opt.Channels
	if channels <= 0 {
		channels = len(rows)
	}
	out := ScopeCounts{
		State:               CountNever,
		CatalogFeedsIndexed: int64(opt.FeedsIndexed),
		CatalogFeedsTotal:   int64(opt.FeedsTotal),
		FeedsKnown:          opt.FeedsKnown,
		ChannelTotal:        channels,
	}
	complete := make([]ScopeRow, 0, len(rows))
	for _, row := range rows {
		if row.Refreshed {
			complete = append(complete, row)
		}
	}
	if len(complete) == 0 {
		if job, ok := failedUncounted(rows); ok {
			out.State = CountFailed
			out.FailReason = strings.TrimSpace(job.Reason)
			out.StartedAt = job.StartedAt
			out.ProgressDone = 0
			out.ProgressTotal = channels
			if out.ProgressTotal < 1 {
				out.ProgressTotal = 1
			}
		}
		out.CatalogNeverIndexed = opt.FeedsKnown && opt.FeedsTotal == 0
		return out
	}
	blobs := make([][]byte, 0, len(complete))
	var dirty int
	var started time.Time
	var reason string
	for _, row := range complete {
		out.Files += row.FileCount
		out.VideosInScope += row.FileCount + row.CatalogCount
		out.Transcripts += row.TranscriptCount
		out.VideosWithTranscript += row.TranscriptCount
		out.Chat += row.ChatCount
		sources := row.Sources
		if sources.Captions == 0 && sources.Local == 0 {
			sources = sourcesFromAutopsy(row.Autopsy)
		}
		out.Sources.Captions += sources.Captions
		out.Sources.Local += sources.Local
		blobs = append(blobs, row.Uploads)
		if !out.SnapshotAt.IsZero() && !row.RefreshedAt.After(out.SnapshotAt) {
			// keep the newest finished time
		} else {
			out.SnapshotAt = row.RefreshedAt
		}
		if row.Dirty {
			dirty++
			if started.IsZero() || (!row.DirtyAt.IsZero() && row.DirtyAt.Before(started)) {
				started = row.DirtyAt
			}
			if job, ok := jobFromUploads(row.Uploads); ok && job.State == CountFailed && reason == "" {
				reason = strings.TrimSpace(job.Reason)
				if started.IsZero() && !job.StartedAt.IsZero() {
					started = job.StartedAt
				}
			}
		}
	}
	if reason == "" {
		if job, ok := failedUncounted(rows); ok {
			reason = strings.TrimSpace(job.Reason)
			if started.IsZero() {
				started = job.StartedAt
			}
		}
	}
	out.Videos = out.VideosInScope
	out.Months = ParseMonths(blobs...)
	out.HasComplete = true
	out.CompleteChannels = len(complete)
	out.State = CountCurrent
	missing := channels - len(complete)
	if missing < 0 {
		missing = 0
	}
	if reason != "" {
		out.State = CountFailed
		out.FailReason = reason
		out.StartedAt = started
		out.ProgressDone = len(complete) - dirty
		if out.ProgressDone < 0 {
			out.ProgressDone = 0
		}
		out.ProgressTotal = channels
		if out.ProgressTotal < 1 {
			out.ProgressTotal = 1
		}
	} else if dirty > 0 || missing > 0 {
		out.State = CountRecounting
		out.StartedAt = started
		out.ProgressDone = len(complete) - dirty
		if out.ProgressDone < 0 {
			out.ProgressDone = 0
		}
		out.ProgressTotal = channels
		if out.ProgressTotal < 1 {
			out.ProgressTotal = 1
		}
	}
	if opt.FeedsKnown {
		out.CatalogNeverIndexed = opt.FeedsTotal == 0
	} else {
		catalog := out.VideosInScope - out.Files
		out.CatalogNeverIndexed = catalog == 0 && out.Files > 0
	}
	return out
}

// BeginRecount keeps the last complete counts and marks the job recounting.
// It does not replace those counts with zeros.
func BeginRecount(last ScopeCounts, started time.Time, total int) ScopeCounts {
	if !last.HasComplete {
		last.State = CountNever
		last.HasComplete = false
		return last
	}
	if total < 1 {
		total = 1
	}
	last.State = CountRecounting
	last.ProgressDone = 0
	last.ProgressTotal = total
	last.StartedAt = started
	last.FailReason = ""
	return last
}

// ShowLastComplete renders last when working is unfinished or failed.
// Zeros on the working snapshot do not replace a finished count.
func ShowLastComplete(last, working ScopeCounts) ScopeCounts {
	if last.HasComplete && (!working.HasComplete || working.State == CountRecounting || working.State == CountFailed || working.State == CountNever) {
		out := last
		if working.State != "" && working.State != CountCurrent {
			out.State = working.State
		}
		out.ProgressDone = working.ProgressDone
		out.ProgressTotal = working.ProgressTotal
		out.StartedAt = working.StartedAt
		out.FailReason = working.FailReason
		return out
	}
	return working
}

// Coverage is videos with a transcript divided by videos in this same snapshot.
type Coverage struct {
	Label       string
	Detail      string
	Note        string
	Numerator   int64
	Denominator int64
}

// Coverage reads only fields on the snapshot. Callers do not pass a second query.
func (s ScopeCounts) Coverage() Coverage {
	if !s.HasComplete {
		return Coverage{Label: "—", Detail: "not counted yet", Note: "not counted yet"}
	}
	denom := s.VideosInScope
	note := "videos with a transcript ÷ videos in scope"
	if s.CatalogNeverIndexed {
		denom = s.Files
		note = "of archived videos; catalog has not been indexed"
	}
	num := s.VideosWithTranscript
	if num < 0 {
		num = 0
	}
	if denom <= 0 {
		return Coverage{Label: "—", Detail: "no videos in scope", Note: "no videos in scope"}
	}
	pct := (num*100 + denom/2) / denom
	return Coverage{
		Label:       itoa(pct) + "%",
		Detail:      itoa(num) + " of " + itoa(denom),
		Note:        note,
		Numerator:   num,
		Denominator: denom,
	}
}

// CompareDelta is the percent change from priorViews to current.
// It is nil when the prior window has no uploads, so callers cannot
// turn an empty window into a percentage of zero.
func CompareDelta(current, priorViews, priorUploads int64) *float64 {
	if priorUploads <= 0 || priorViews <= 0 {
		return nil
	}
	pct := (float64(current-priorViews) / float64(priorViews)) * 100
	return &pct
}

// ParseMonths reads uploads_by_month. A month is included only when it carries
// a count. A count of zero is kept. Object keys that are not months, including
// "$in" and "_count_job", are not points.
func ParseMonths(raws ...[]byte) []MonthPoint {
	acc := map[string]MonthPoint{}
	for _, raw := range raws {
		addMonthBlob(acc, raw)
	}
	if len(acc) == 0 {
		return nil
	}
	keys := make([]string, 0, len(acc))
	for key := range acc {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]MonthPoint, 0, len(keys))
	for _, key := range keys {
		out = append(out, acc[key])
	}
	return out
}

func addMonthBlob(dst map[string]MonthPoint, raw []byte) {
	raw = bytesTrim(raw)
	if len(raw) == 0 {
		return
	}
	switch raw[0] {
	case '{':
		var keyed map[string]json.RawMessage
		if err := json.Unmarshal(raw, &keyed); err != nil {
			return
		}
		for key, msg := range keyed {
			if !monthKey(key) {
				continue
			}
			point, ok := parseMonthValue(key, msg)
			if !ok {
				continue
			}
			dst[key] = addMonth(dst[key], point)
		}
	case '[':
		var list []map[string]any
		if err := json.Unmarshal(raw, &list); err != nil {
			return
		}
		for _, obj := range list {
			key := firstString(obj, "month", "ym", "label")
			if !monthKey(key) {
				continue
			}
			msg, err := json.Marshal(obj)
			if err != nil {
				continue
			}
			point, ok := parseMonthValue(key, msg)
			if !ok {
				continue
			}
			dst[key] = addMonth(dst[key], point)
		}
	}
}

func addMonth(a, b MonthPoint) MonthPoint {
	a.Month = b.Month
	a.Uploads += b.Uploads
	a.LongViews += b.LongViews
	a.ShortViews += b.ShortViews
	a.LongLikes += b.LongLikes
	a.ShortLikes += b.ShortLikes
	a.LongSeconds += b.LongSeconds
	a.ShortSeconds += b.ShortSeconds
	a.LongDurN += b.LongDurN
	a.ShortDurN += b.ShortDurN
	a.LongUploads += b.LongUploads
	a.ShortUploads += b.ShortUploads
	a.HasViews = a.HasViews || b.HasViews
	return a
}

type storedMonthJSON struct {
	Video        int   `json:"video"`
	Livestream   int   `json:"livestream"`
	Short        int   `json:"short"`
	LongViews    int64 `json:"long_views"`
	ShortViews   int64 `json:"short_views"`
	LongLikes    int64 `json:"long_likes"`
	ShortLikes   int64 `json:"short_likes"`
	LongSeconds  int64 `json:"long_seconds"`
	ShortSeconds int64 `json:"short_seconds"`
	LongDurN     int   `json:"long_dur_n"`
	ShortDurN    int   `json:"short_dur_n"`
	Count        int64 `json:"count"`
	Uploads      int64 `json:"uploads"`
}

func parseMonthValue(key string, msg json.RawMessage) (MonthPoint, bool) {
	trimmed := bytesTrim(msg)
	if len(trimmed) == 0 {
		return MonthPoint{}, false
	}
	point := MonthPoint{Month: key}
	if trimmed[0] != '{' {
		var n int64
		if err := json.Unmarshal(trimmed, &n); err != nil {
			return MonthPoint{}, false
		}
		point.Uploads = n
		return point, true
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil {
		return MonthPoint{}, false
	}
	var month storedMonthJSON
	if err := json.Unmarshal(trimmed, &month); err != nil {
		return MonthPoint{}, false
	}
	_, video := keys["video"]
	_, live := keys["livestream"]
	_, short := keys["short"]
	_, count := keys["count"]
	_, uploads := keys["uploads"]
	if !video && !live && !short && !count && !uploads {
		return MonthPoint{}, false
	}
	if video || live || short {
		point.Uploads = int64(month.Video + month.Livestream + month.Short)
		point.LongUploads = int64(month.Video + month.Livestream)
		point.ShortUploads = int64(month.Short)
	} else if count {
		point.Uploads = month.Count
	} else {
		point.Uploads = month.Uploads
	}
	_, longViews := keys["long_views"]
	_, shortViews := keys["short_views"]
	point.HasViews = longViews || shortViews
	point.LongViews = month.LongViews
	point.ShortViews = month.ShortViews
	point.LongLikes = month.LongLikes
	point.ShortLikes = month.ShortLikes
	point.LongSeconds = month.LongSeconds
	point.ShortSeconds = month.ShortSeconds
	point.LongDurN = month.LongDurN
	point.ShortDurN = month.ShortDurN
	return point, true
}

func sourcesFromAutopsy(raw []byte) TranscriptSources {
	raw = bytesTrim(raw)
	if len(raw) == 0 {
		return TranscriptSources{}
	}
	var doc struct {
		TranscriptSources TranscriptSources `json:"transcript_sources"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return TranscriptSources{}
	}
	return doc.TranscriptSources
}

func failedUncounted(rows []ScopeRow) (countJob, bool) {
	for _, row := range rows {
		if row.Refreshed {
			continue
		}
		job, ok := jobFromUploads(row.Uploads)
		if ok && job.State == CountFailed {
			return job, true
		}
	}
	return countJob{}, false
}

func jobFromUploads(raw []byte) (countJob, bool) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return countJob{}, false
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return countJob{}, false
	}
	msg, ok := doc["_count_job"]
	if !ok {
		return countJob{}, false
	}
	var job countJob
	if err := json.Unmarshal(msg, &job); err != nil {
		return countJob{}, false
	}
	return job, true
}

func monthKey(month string) bool {
	if strings.HasPrefix(month, "$") || strings.HasPrefix(month, "_") {
		return false
	}
	_, err := time.Parse("2006-01", month)
	return err == nil
}

func bytesTrim(raw []byte) []byte {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" || string(raw) == "[]" {
		return nil
	}
	return raw
}

func firstString(obj map[string]any, keys ...string) string {
	for _, key := range keys {
		s, ok := obj[key].(string)
		if ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
