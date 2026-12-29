package content

import (
	"encoding/json"
	"math"
	"strconv"
	"time"

	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/db"
)

// declineAcc is one upload month from the shared scope snapshot.
// View, like, and length fields are lifetime totals of videos uploaded that
// month. Rewind does not store views gained during the month.
type declineAcc struct {
	longViews    int64
	shortViews   int64
	longLikes    int64
	shortLikes   int64
	longSeconds  int64
	shortSeconds int64
	longDur      int
	shortDur     int
	longUploads  int
	shortUploads int
}

type declineFormat struct {
	Views       []int64  `json:"views"`
	ViewsText   []string `json:"viewsText"`
	Avg         []int64  `json:"avg"`
	AvgText     []string `json:"avgText"`
	Length      []int64  `json:"length"`
	LengthText  []string `json:"lengthText"`
	Uploads     []int64  `json:"uploads"`
	UploadsText []string `json:"uploadsText"`
	Likes       []int64  `json:"likes"`
	LikesText   []string `json:"likesText"`
}

type declinePayload struct {
	Months       []string                                      `json:"months"`
	Labels       []string                                      `json:"labels"`
	Long         declineFormat                                 `json:"long"`
	Short        declineFormat                                 `json:"short"`
	Both         declineFormat                                 `json:"both"`
	Cards        map[string]map[string][]templates.DeclineCard `json:"cards"`
	MetricLabels map[string]string                             `json:"metricLabels"`
	Current      string                                        `json:"current"`
}

const declineEmptyNote = "Analyze this creator to fill views, length, and likes by month."

func declineView(rows []*db.ListAnalyzerRollupsRow, now time.Time) templates.DeclineView {
	snap := analyzer.Counts(scopeRows(rows), analyzer.ScopeOptions{Channels: len(rows)})
	return declineFromSnapshot(snap, now)
}

func declineFromSnapshot(snap analyzer.ScopeCounts, now time.Time) templates.DeclineView {
	current := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	summed := map[string]declineAcc{}
	ready := false
	for _, point := range snap.Months {
		if point.HasViews {
			ready = true
		}
		summed[point.Month] = declineAcc{
			longViews:    point.LongViews,
			shortViews:   point.ShortViews,
			longLikes:    point.LongLikes,
			shortLikes:   point.ShortLikes,
			longSeconds:  point.LongSeconds,
			shortSeconds: point.ShortSeconds,
			longDur:      point.LongDurN,
			shortDur:     point.ShortDurN,
			longUploads:  int(point.LongUploads),
			shortUploads: int(point.ShortUploads),
		}
	}
	months := declineMonths(summed, current)
	if !ready || len(months) == 0 {
		return templates.DeclineView{Note: declineEmptyNote}
	}
	payload := declineSeries(months, summed, current)
	raw, err := json.Marshal(payload)
	if err != nil {
		return templates.DeclineView{Note: declineEmptyNote}
	}
	return templates.DeclineView{
		Ready:      true,
		Note:       "Lifetime views on videos uploaded that month.",
		ChartLabel: payload.MetricLabels["views"],
		Chart:      declineBars(payload, "long", "views", 24, current),
		Cards:      payload.Cards["long"]["24"],
		ShortCards: payload.Cards["short"]["24"],
		JSON:       string(raw),
	}
}

func declineChannelID(channels []templates.CreatorChip) string {
	for _, ch := range channels {
		if ch.On && ch.ID != "" {
			return ch.ID
		}
	}
	for _, ch := range channels {
		if ch.ID != "" {
			return ch.ID
		}
	}
	return ""
}

func declineMonths(summed map[string]declineAcc, current time.Time) []time.Time {
	var first, last time.Time
	for key := range summed {
		t, err := time.Parse("2006-01", key)
		if err != nil {
			continue
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		if t.After(last) {
			last = t
		}
	}
	if first.IsZero() {
		return nil
	}
	if current.After(last) {
		last = current
	}
	var out []time.Time
	for t := first; !t.After(last); t = t.AddDate(0, 1, 0) {
		out = append(out, t)
	}
	return out
}

func declineSeries(months []time.Time, summed map[string]declineAcc, current time.Time) declinePayload {
	n := len(months)
	payload := declinePayload{
		Months:       make([]string, n),
		Labels:       make([]string, n),
		Long:         newDeclineFormat(n),
		Short:        newDeclineFormat(n),
		Both:         newDeclineFormat(n),
		MetricLabels: declineMetricLabels(),
		Current:      current.UTC().Format("2006-01"),
	}
	for i, month := range months {
		payload.Months[i] = month.Format("2006-01")
		payload.Labels[i] = declineLabel(month)
		item := summed[payload.Months[i]]
		fillDecline(&payload.Long, i, item.longViews, item.longLikes, item.longSeconds, item.longDur, item.longUploads)
		fillDecline(&payload.Short, i, item.shortViews, item.shortLikes, item.shortSeconds, item.shortDur, item.shortUploads)
		fillDecline(&payload.Both, i,
			item.longViews+item.shortViews,
			item.longLikes+item.shortLikes,
			item.longSeconds+item.shortSeconds,
			item.longDur+item.shortDur,
			item.longUploads+item.shortUploads,
		)
	}
	payload.Cards = map[string]map[string][]templates.DeclineCard{
		"long":  declineCardSet(months, payload.Long, current),
		"short": declineCardSet(months, payload.Short, current),
		"both":  declineCardSet(months, payload.Both, current),
	}
	return payload
}

func declineMetricLabels() map[string]string {
	return map[string]string{
		"views":   "Lifetime views on uploads",
		"avg":     "Average views per upload",
		"length":  "Average length",
		"uploads": "Uploads",
		"likes":   "Likes on uploads",
	}
}

func newDeclineFormat(n int) declineFormat {
	return declineFormat{
		Views:       make([]int64, n),
		ViewsText:   make([]string, n),
		Avg:         make([]int64, n),
		AvgText:     make([]string, n),
		Length:      make([]int64, n),
		LengthText:  make([]string, n),
		Uploads:     make([]int64, n),
		UploadsText: make([]string, n),
		Likes:       make([]int64, n),
		LikesText:   make([]string, n),
	}
}

func fillDecline(dst *declineFormat, i int, views, likes, seconds int64, durN, uploads int) {
	dst.Views[i] = views
	dst.ViewsText[i] = compactCount(views)
	dst.Likes[i] = likes
	dst.LikesText[i] = compactCount(likes)
	dst.Uploads[i] = int64(uploads)
	dst.UploadsText[i] = compactCount(int64(uploads))
	dst.Avg[i] = divCount(views, uploads)
	dst.AvgText[i] = compactCount(dst.Avg[i])
	dst.Length[i] = divCount(seconds, durN)
	dst.LengthText[i] = formatLength(dst.Length[i])
}

func declineCardSet(months []time.Time, block declineFormat, current time.Time) map[string][]templates.DeclineCard {
	return map[string][]templates.DeclineCard{
		"12":  declineCards(months, block, current, 12),
		"24":  declineCards(months, block, current, 24),
		"all": declineCards(months, block, current, 0),
	}
}

func declineCards(months []time.Time, block declineFormat, current time.Time, window int) []templates.DeclineCard {
	start, end := declineWindow(len(months), window)
	peak := templates.DeclineCard{Label: "Peak", Value: "—"}
	latest := templates.DeclineCard{Label: "Latest month", Value: "—"}
	uploads := templates.DeclineCard{Label: "Uploads", Value: "—"}
	avg := templates.DeclineCard{Label: "Average views", Value: "—"}
	length := templates.DeclineCard{Label: "Average length", Value: "—"}
	if start >= end {
		return []templates.DeclineCard{peak, latest, uploads, avg, length}
	}
	peakAt := months[start]
	peakVal := block.Views[start]
	for i := start + 1; i < end; i++ {
		if block.Views[i] > peakVal || (block.Views[i] == peakVal && months[i].After(peakAt)) {
			peakVal = block.Views[i]
			peakAt = months[i]
		}
	}
	peak.Value = compactCount(peakVal)
	peak.Detail = peakAt.Format("Jan 2006")

	// The newest finished month in the window. The in-progress month is current.
	latestIdx := -1
	for i := end - 1; i >= start; i-- {
		if months[i].Before(current) {
			latestIdx = i
			break
		}
	}
	if latestIdx < 0 {
		return []templates.DeclineCard{peak, latest, uploads, avg, length}
	}
	when := months[latestIdx]
	latest.Label = when.Format("Jan 2006")
	latest.Value = compactCount(block.Views[latestIdx])
	latest.Detail = comparePhrase(block.Views, block.Uploads, months, latestIdx, when.AddDate(0, -1, 0)) +
		" · " + comparePhrase(block.Views, block.Uploads, months, latestIdx, when.AddDate(-1, 0, 0))
	uploads.Value = strconv.FormatInt(block.Uploads[latestIdx], 10)
	avg.Value = compactCount(block.Avg[latestIdx])
	length.Value = block.LengthText[latestIdx]
	return []templates.DeclineCard{peak, latest, uploads, avg, length}
}

func comparePhrase(views, uploads []int64, months []time.Time, latest int, other time.Time) string {
	thenViews := int64(0)
	thenUploads := int64(0)
	found := false
	key := other.Format("2006-01")
	for i, month := range months {
		if month.Format("2006-01") == key {
			thenViews = views[i]
			if i < len(uploads) {
				thenUploads = uploads[i]
			}
			found = true
			break
		}
	}
	label := " vs " + other.Format("Jan 2006")
	delta := analyzer.CompareDelta(views[latest], thenViews, thenUploads)
	if delta == nil {
		if !found || thenUploads <= 0 {
			return "no uploads" + label
		}
		return "no baseline" + label
	}
	return pctPhrase(views[latest], thenViews) + label
}

func declineBars(payload declinePayload, format, metric string, window int, current time.Time) []templates.CreatorBar {
	block := payload.Long
	switch format {
	case "short":
		block = payload.Short
	case "both":
		block = payload.Both
	}
	nums, texts := declineMetric(block, metric)
	start, end := declineWindow(len(payload.Months), window)
	for start < end-1 && nums[start] == 0 {
		start++
	}
	if start >= end {
		return nil
	}
	max := int64(1)
	for i := start; i < end; i++ {
		if nums[i] > max {
			max = nums[i]
		}
	}
	out := make([]templates.CreatorBar, 0, end-start)
	for i := start; i < end; i++ {
		height := 0
		if nums[i] > 0 {
			height = int(nums[i] * 100 / max)
			if height < 4 {
				height = 4
			}
		}
		out = append(out, templates.CreatorBar{
			Label:   payload.Labels[i],
			Month:   payload.Months[i],
			Count:   nums[i],
			Height:  height,
			Text:    texts[i],
			Partial: payload.Months[i] == current.UTC().Format("2006-01"),
		})
	}
	return out
}

func declineMetric(block declineFormat, metric string) ([]int64, []string) {
	switch metric {
	case "avg":
		return block.Avg, block.AvgText
	case "length":
		return block.Length, block.LengthText
	case "uploads":
		return block.Uploads, block.UploadsText
	case "likes":
		return block.Likes, block.LikesText
	default:
		return block.Views, block.ViewsText
	}
}

func declineWindow(n, months int) (int, int) {
	if n <= 0 {
		return 0, 0
	}
	if months <= 0 || months >= n {
		return 0, n
	}
	return n - months, n
}

func declineLabel(t time.Time) string {
	if t.Month() == time.January {
		return t.Format("Jan 06")
	}
	return t.Format("Jan")
}

func divCount(sum int64, n int) int64 {
	if n <= 0 {
		return 0
	}
	return sum / int64(n)
}

func compactCount(n int64) string {
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	switch {
	case n >= 1_000_000_000:
		return sign + oneDecimal(float64(n)/1_000_000_000) + "B"
	case n >= 1_000_000:
		return sign + oneDecimal(float64(n)/1_000_000) + "M"
	case n >= 1_000:
		return sign + oneDecimal(float64(n)/1_000) + "K"
	default:
		return sign + strconv.FormatInt(n, 10)
	}
}

func oneDecimal(v float64) string {
	scaled := math.Round(v * 10)
	whole := int64(scaled) / 10
	frac := int64(scaled) % 10
	if frac < 0 {
		frac = -frac
	}
	return strconv.FormatInt(whole, 10) + "." + strconv.FormatInt(frac, 10)
}

func formatLength(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	h := seconds / 3600
	m := (seconds % 3600) / 60
	s := seconds % 60
	if h > 0 {
		return strconv.FormatInt(h, 10) + ":" + twoDigits(int(m)) + ":" + twoDigits(int(s))
	}
	return strconv.FormatInt(m, 10) + ":" + twoDigits(int(s))
}

func pctPhrase(now, then int64) string {
	if then == 0 {
		if now == 0 {
			return "flat"
		}
		return "no baseline"
	}
	if now == then {
		return "flat"
	}
	pct := int(math.Round((float64(now-then) / float64(then)) * 100))
	if pct == 0 {
		if now > then {
			pct = 1
		} else {
			pct = -1
		}
	}
	if pct > 0 {
		return "up " + strconv.Itoa(pct) + "%"
	}
	return "down " + strconv.Itoa(-pct) + "%"
}
