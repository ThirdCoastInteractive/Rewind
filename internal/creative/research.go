package creative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/censor"
)

func init() {
	register("callbacks", "Search archive dialogue for q with optional creator_id, audio_rank and offset. Returns ranked lore items with timestamps, speaker and wiki citations when available, and recurring phrases across the matching episodes.", false, callbacks)
	register("catchphrases", "Discover repeated 2–5 word phrases without a seed. Requires creator_id. Reviews a page of 12 episodes (up to 24000 words per episode), returns phrases ranked by distinct episodes and specificity, and performances of the top phrase. Optional offset, phrase to inspect another result, audio_rank=true for measured ranking of up to eight performances.", false, catchphrases)
	register("context", "Collect approved preferences, creative briefs, branding and lore. Optional show, person_id and q.", false, creativeContext)
	validators = append(validators, validateNotes)
}
func validateNotes(p Project) error {
	for _, i := range p.Items {
		if i.Kind != "comment" {
			continue
		}
		lo, hi := vnum(i.Data, "start_us"), vnum(i.Data, "end_us")
		if lo < 0 || hi < 0 || hi != 0 && hi <= lo {
			return errors.New("comment end must follow start")
		}
		if i.Data["region"] != nil {
			b := vlist[float64](i.Data["region"])
			if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 || b[0]+b[2] > 1 || b[1]+b[3] > 1 {
				return errors.New("region must be x,y,width,height within the image (0–1)")
			}
		}
	}
	return nil
}
func creativeContext(_ context.Context, _ Service, p Project, a map[string]any) (Result, error) {
	out := []Item{}
	for _, id := range sortedItemIDs(p) {
		i := p.Items[id]
		if !accepted(i) || !slices.Contains([]string{"preference", "writing", "lore", "board", "brand", "style", "character", "end_card"}, i.Kind) {
			continue
		}
		ok := true
		for _, key := range []string{"show", "person_id"} {
			if vstr(a, key) != "" && vstr(i.Data, key) != "" && vstr(a, key) != vstr(i.Data, key) {
				ok = false
			}
		}
		if ok && strings.Contains(strings.ToLower(i.Name+" "+fmt.Sprint(i.Data)), strings.ToLower(vstr(a, "q"))) {
			out = append(out, i)
		}
	}
	return Result{Value: out}, nil
}
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(text, "’", "'")), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' })
}
func callbacks(ctx context.Context, s Service, _ Project, a map[string]any) (Result, error) {
	query := vstr(a, "q")
	if len(query) < 2 || len(query) > 150 {
		return Result{}, errors.New("enter a word or phrase (2–150 bytes)")
	}
	params := &db.SearchTranscriptsParams{TenantID: s.TenantID, Phrase: true, PhraseTexts: []string{query}, PageLimit: 24, PageOffset: int32(vnum(a, "offset"))}
	if params.PageOffset < 0 {
		return Result{}, errors.New("negative offset")
	}
	if id := vstr(a, "creator_id"); id != "" {
		if e := params.CreatorID.Scan(id); e != nil {
			return Result{}, e
		}
	}
	q := s.DB.Queries(ctx)
	rows, e := q.SearchTranscripts(ctx, params)
	if e != nil {
		return Result{}, e
	}
	found := []Item{}
	freq := map[string]int{}
	episodes := map[string]bool{}
	for _, r := range rows {
		id := r.VideoID.String()
		if episodes[id] || s.AllowVideo != nil && !s.AllowVideo(id) {
			continue
		}
		if _, e = q.GetVideoPreviewMetadataByTenant(ctx, &db.GetVideoPreviewMetadataByTenantParams{ID: r.VideoID, TenantID: s.TenantID}); e != nil {
			continue
		}
		transcript, e := q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: r.VideoID, Lang: r.Lang})
		if e != nil {
			continue
		}
		cues, e := censor.LoadRich(transcript.Cues)
		if e != nil {
			continue
		}
		episodes[id] = true
		speakers, _ := speakeridentity.Load(ctx, q, r.VideoID)
		seen := map[string]bool{}
		matches := 0
		for j, c := range cues {
			if c.End <= c.Start || c.Start < 0 || !strings.Contains(strings.ToLower(c.Text), strings.ToLower(query)) {
				continue
			}
			phrase := words(c.Text)
			for n := 2; n <= 5; n++ {
				for k := 0; k+n <= len(phrase); k++ {
					key := strings.Join(phrase[k:k+n], " ")
					if !seen[key] && len(key) > 5 {
						freq[key]++
						seen[key] = true
					}
				}
			}
			speaker := ""
			active := map[string]float64{}
			for _, turn := range speakers.Turns {
				if overlap := min(turn.End, c.End) - max(turn.Start, c.Start); overlap > 0 {
					active[turn.Speaker] += overlap
					if active[turn.Speaker] > active[speaker] {
						speaker = turn.Speaker
					}
				}
			}
			who := speakers.Label(speaker)
			length := c.End - c.Start
			score := min(1, active[speaker]/length) + 1/(1+math.Abs(float64(len(phrase))/length-2.7))
			if len(active) > 1 {
				score *= .35
			}
			data := map[string]any{"text": c.Text, "episode": r.Title, "video_id": id, "start_us": int64(c.Start * 1e6), "end_us": int64(c.End * 1e6), "speaker": who.DisplayName, "person_id": who.PersonID, "wiki_url": who.WikiURL, "speakers": len(active), "score": audioRound(score), "query": query}
			if r.UploadDate.Valid {
				data["date"] = r.UploadDate.Time.Format("2006-01-02")
			}
			if j > 0 {
				data["before"] = cues[j-1].Text
			}
			if j+1 < len(cues) {
				data["after"] = cues[j+1].Text
			}
			found = append(found, Item{ID: uuid.NewSHA1(r.VideoID.Bytes, []byte(fmt.Sprintf("lore:%f:%s", c.Start, c.Text))).String(), Kind: "lore", Name: fmt.Sprintf("%.100s · %.2fs", c.Text, c.Start), Status: "draft", Data: data})
			matches++
			if matches >= 8 {
				break
			}
		}
	}
	slices.SortStableFunc(found, func(a, b Item) int { return int((vnum(b.Data, "score") - vnum(a.Data, "score")) * 1000) })
	if a["audio_rank"] == true {
		rankPerformances(ctx, s, found)
	}
	recurring := []string{}
	for phrase, n := range freq {
		if n > 1 {
			recurring = append(recurring, phrase)
		}
	}
	slices.SortFunc(recurring, func(a, b string) int {
		if freq[a] != freq[b] {
			return freq[b] - freq[a]
		}
		return strings.Compare(a, b)
	})
	recurring = recurring[:min(len(recurring), 20)]
	counts := map[string]int{}
	for _, k := range recurring {
		counts[k] = freq[k]
	}
	return Result{Value: map[string]any{"matches": found, "recurring": counts, "has_more": len(rows) == 24}}, nil
}

// Count at most one vote per episode. Score longer phrases more highly and
// collapse shorter fragments when they occur in exactly the same episodes.
type phraseIndex map[string]uint16

func (index phraseIndex) add(text string, episode int) {
	tokens := words(text)
	for i := range tokens {
		content := false
		for j := i; j < len(tokens) && j < i+5; j++ {
			if len(tokens[j]) > 48 {
				break
			}
			switch tokens[j] {
			case "i", "the", "a", "an", "of", "for", "in", "that", "and", "is", "it", "to", "you", "we", "they", "are", "was", "he", "she", "so", "on", "my", "this", "me", "but", "with", "what", "do", "be", "if", "as", "at", "just", "like", "can", "don't", "it's", "i'm", "i'll", "you're", "that's":
			default:
				content = true
			}
			if !content || j == i {
				continue
			}
			key := strings.Join(tokens[i:j+1], " ")
			if len(key) > 5 && len(key) <= 150 {
				index[key] |= 1 << episode
			}
		}
	}
}

type recurringLine struct {
	Phrase   string `json:"phrase"`
	Episodes int    `json:"episodes"`
	Score    int    `json:"score"`
}

func (index phraseIndex) rank() []recurringLine {
	out := []recurringLine{}
	for key, mask := range index {
		count := bits.OnesCount16(mask)
		if count < 2 {
			continue
		}
		out = append(out, recurringLine{key, count, count * (3 + strings.Count(key, " "))})
	}
	slices.SortFunc(out, func(a, b recurringLine) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		if a.Episodes != b.Episodes {
			return b.Episodes - a.Episodes
		}
		return strings.Compare(a.Phrase, b.Phrase)
	})
	keep := out[:0]
	for _, line := range out {
		redundant := false
		for _, selected := range keep {
			if index[line.Phrase] == index[selected.Phrase] && strings.Contains(" "+selected.Phrase+" ", " "+line.Phrase+" ") {
				redundant = true
				break
			}
		}
		if !redundant {
			keep = append(keep, line)
		}
		if len(keep) == 20 {
			break
		}
	}
	return keep
}

type phraseEpisode struct {
	row  *db.CreativeCreatorEpisodesRow
	cues []censor.RichCue
}

func catchphrases(ctx context.Context, s Service, _ Project, a map[string]any) (Result, error) {
	creator, err := projectID(vstr(a, "creator_id"))
	if err != nil {
		return Result{}, errors.New("select a creator UUID to discover recurring phrases")
	}
	offset := vnum(a, "offset")
	if offset < 0 || offset > 1000000 || math.Trunc(offset) != offset {
		return Result{}, errors.New("invalid episode offset")
	}
	query := strings.Join(words(vstr(a, "phrase")), " ")
	if len(query) > 150 {
		return Result{}, errors.New("choose a phrase up to 150 bytes")
	}
	q := s.DB.Queries(ctx)
	index := phraseIndex{}
	var episodes []phraseEpisode
	const size = 12
	more := false
	truncated := 0
	// Keep only compact cue text and times after each batch. Rich word arrays
	// from hours-long archives do not need to stay live during ranking.
	for batch := 0; batch < size; batch += 3 {
		limit := 3
		if batch == size-3 {
			limit++
		}
		rows, e := q.CreativeCreatorEpisodes(ctx, &db.CreativeCreatorEpisodesParams{TenantID: s.TenantID, CreatorID: creator, PageOffset: int32(offset) + int32(batch), PageLimit: int32(limit)})
		if e != nil {
			return Result{}, e
		}
		if len(rows) > 3 {
			more = true
			rows = rows[:3]
		}
		for _, r := range rows {
			if s.AllowVideo != nil && !s.AllowVideo(r.VideoID.String()) {
				continue
			}
			cues, e := censor.LoadRich(r.Cues)
			r.Cues = nil
			if e != nil {
				continue
			}
			episode := phraseEpisode{row: r}
			count := 0
			for _, c := range cues {
				if c.Start < 0 || c.End <= c.Start || c.Text == "" || len(c.Text) > 4096 {
					continue
				}
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
				count += len(words(c.Text))
				if count > 24000 {
					truncated++
					break
				}
				if query == "" {
					index.add(c.Text, len(episodes))
				}
				episode.cues = append(episode.cues, censor.RichCue{Text: c.Text, Start: c.Start, End: c.End})
			}
			episodes = append(episodes, episode)
		}
		if len(rows) < 3 {
			break
		}
	}
	ranked := index.rank()
	if query == "" && len(ranked) > 0 {
		query = ranked[0].Phrase
	}
	matches := []Item{}
	if query != "" {
		for _, ep := range episodes {
			r := ep.row
			var speakers speakeridentity.State
			n := 0
			for j, c := range ep.cues {
				if !strings.Contains(" "+strings.Join(words(c.Text), " ")+" ", " "+query+" ") {
					continue
				}
				if n == 0 {
					speakers, _ = speakeridentity.Load(ctx, q, r.VideoID)
				}
				found := phrasePerformance(ep, j, query, speakers)
				matches = append(matches, found)
				n++
				if n == 4 {
					break
				}
			}
		}
	}
	slices.SortStableFunc(matches, func(a, b Item) int { return int((vnum(b.Data, "score") - vnum(a.Data, "score")) * 1000) })
	if a["audio_rank"] == true {
		rankPerformances(ctx, s, matches)
	}
	return Result{Value: map[string]any{"phrases": ranked, "selected": query, "matches": matches, "episode_count": len(episodes), "truncated_episodes": truncated, "has_more": more, "next_offset": int(offset) + size}}, nil
}

func phrasePerformance(ep phraseEpisode, j int, query string, speakers speakeridentity.State) Item {
	r, c := ep.row, ep.cues[j]
	active := map[string]float64{}
	speaker := ""
	for _, turn := range speakers.Turns {
		if overlap := min(turn.End, c.End) - max(turn.Start, c.Start); overlap > 0 {
			active[turn.Speaker] += overlap
			if active[turn.Speaker] > active[speaker] {
				speaker = turn.Speaker
			}
		}
	}
	who := speakers.Label(speaker)
	coverage := min(1, active[speaker]/(c.End-c.Start))
	score := coverage + float64(len(words(query)))/float64(max(1, len(words(c.Text))))
	if len(active) > 1 {
		score *= .35
	}
	data := map[string]any{"text": c.Text, "episode": r.Title, "video_id": r.VideoID.String(), "start_us": int64(c.Start * 1e6), "end_us": int64(c.End * 1e6), "speaker": who.DisplayName, "person_id": who.PersonID, "wiki_url": who.WikiURL, "speakers": len(active), "score": audioRound(score), "query": query}
	if r.UploadDate.Valid {
		data["date"] = r.UploadDate.Time.Format("2006-01-02")
	}
	if j > 0 {
		data["before"] = ep.cues[j-1].Text
	}
	if j+1 < len(ep.cues) {
		data["after"] = ep.cues[j+1].Text
	}
	return Item{ID: uuid.NewSHA1(r.VideoID.Bytes, []byte(fmt.Sprintf("lore:%f:%s", c.Start, c.Text))).String(), Kind: "lore", Name: fmt.Sprintf("%.100s · %.2fs", c.Text, c.Start), Status: "draft", Data: data}
}

// Rank a bounded shortlist, preserving its original order as the tiebreaker.
// Missing audio and absent music evidence stay explicitly unknown.
func rankPerformances(ctx context.Context, s Service, items []Item) {
	shortlist := items[:min(8, len(items))]
	q := s.DB.Queries(ctx)
	for _, item := range shortlist {
		d := item.Data
		start, end := int64(vnum(d, "start_us")), int64(vnum(d, "end_us"))
		w := audioWindow{Source: vstr(d, "video_id"), Start: start, Duration: min(end-start, 12e6)}
		if w.Duration < 100000 {
			continue
		}
		report, err := w.analyze(ctx, s, Project{})
		if err != nil {
			d["audio_rank"] = "unavailable"
			continue
		}
		uid, err := projectID(w.Source)
		if err != nil {
			continue
		}
		music := -1.
		if set, e := q.GetLatestAudioEventSet(ctx, uid); e == nil && set.Status == "succeeded" {
			if events, e := q.ListMediaEventsForSet(ctx, set.ID); e == nil {
				var coverage audioevents.Coverage
				if json.Unmarshal(set.Coverage, &coverage) == nil && coverage.Start*1e6 <= float64(start) && coverage.End*1e6 >= float64(end) {
					music = 0
				}
				for _, ev := range events {
					if ev.Kind == "music" && ev.StartTs*1e6 < float64(end) && ev.EndTs*1e6 > float64(start) {
						music = max(music, ev.ScorePeak)
					}
				}
			}
		}
		scorePerformance(d, report, music)
	}
	slices.SortStableFunc(shortlist, func(a, b Item) int { return int((vnum(b.Data, "score") - vnum(a.Data, "score")) * 1000) })
}

func scorePerformance(d map[string]any, r audioReport, music float64) {
	var intensity, clarity float64
	for _, pt := range r.Energy {
		intensity += pt.Tension
		// Prefer audible speech with some upper-frequency content. This is a
		// signal-quality heuristic, not a recognition confidence score.
		clarity += min(1, max(0, (pt.DB+60)/30)) * min(1, .5+pt.Brightness*3)
	}
	n := float64(max(1, len(r.Energy)))
	intensity /= n
	clarity /= n
	if r.Mastering.Peak > -.3 || r.Mastering.Clipped > 0 {
		clarity *= .55
	}
	score := vnum(d, "score")*.35 + clarity + intensity*.6
	if vnum(d, "speakers") > 1 {
		score *= .45
	}
	if music >= 0 {
		d["music_score"] = audioRound(music)
		score *= 1 - .7*min(1, music)
	}
	d["audio_rank"] = "measured"
	d["intensity"] = audioRound(intensity)
	d["clarity"] = audioRound(clarity)
	d["score"] = audioRound(score)
}
