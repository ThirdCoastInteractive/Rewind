package deadzone

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/pkg/captions"
)

const absorbSlack = 0.05

// TrimResult counts rows a trim removed. The video file is not one of them.
type TrimResult struct {
	CuesRemoved     int
	TurnsRemoved    int
	ChaptersRemoved int
	EventsRemoved   int
	VisualRemoved   int
	FacesRemoved    int
	SpeechRemoved   int
	Start           float64
	End             float64
}

// Notice describes a trim in the processing panel.
func (r TrimResult) Notice() string {
	return fmt.Sprintf("Removed %s, %s, %s, %s, %s, %s, and %s from %s to %s. Later transcription, chapters, speakers, sound events, visual search, and faces skip that range. The video file stays.",
		countPhrase(r.CuesRemoved, "caption line", "caption lines"),
		countPhrase(r.TurnsRemoved, "speaker turn", "speaker turns"),
		countPhrase(r.ChaptersRemoved, "chapter", "chapters"),
		countPhrase(r.EventsRemoved, "sound event", "sound events"),
		countPhrase(r.VisualRemoved, "visual sample", "visual samples"),
		countPhrase(r.FacesRemoved, "face sample", "face samples"),
		countPhrase(r.SpeechRemoved, "speech score", "speech scores"),
		Clock(r.Start), Clock(r.End))
}

func countPhrase(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// Spans lists the skip ranges stored for one video.
func Spans(ctx context.Context, q *db.Queries, videoID pgtype.UUID) ([]Span, error) {
	if q == nil || !videoID.Valid {
		return nil, nil
	}
	rows, err := q.ListProcessingDeadzones(ctx, videoID)
	if err != nil {
		return nil, err
	}
	out := make([]Span, 0, len(rows))
	for _, row := range rows {
		if row == nil || !(row.EndSeconds > row.StartSeconds) {
			continue
		}
		out = append(out, Span{Start: row.StartSeconds, End: row.EndSeconds})
	}
	return out, nil
}

// Pairs lists skip ranges as coverage pairs.
func Pairs(ctx context.Context, q *db.Queries, videoID pgtype.UUID) ([][2]float64, error) {
	spans, err := Spans(ctx, q, videoID)
	if err != nil {
		return nil, err
	}
	out := make([][2]float64, len(spans))
	for i, span := range spans {
		out[i] = [2]float64{span.Start, span.End}
	}
	return out, nil
}

// Save stores one skip range. Overlapping and touching ranges become one row.
// An in-progress transcript absorbs the range. A finished transcript is left
// alone until Trim.
func Save(ctx context.Context, q *db.Queries, videoID pgtype.UUID, start, end, duration float64) (*db.VideoProcessingDeadzone, error) {
	if q == nil {
		return nil, fmt.Errorf("database is unavailable")
	}
	if _, err := q.LockVideoForContext(ctx, videoID); err != nil {
		return nil, err
	}
	return saveLocked(ctx, q, videoID, start, end, duration)
}

func saveLocked(ctx context.Context, q *db.Queries, videoID pgtype.UUID, start, end, duration float64) (*db.VideoProcessingDeadzone, error) {
	if err := Validate(start, end, duration); err != nil {
		return nil, err
	}
	rows, err := q.ListProcessingDeadzones(ctx, videoID)
	if err != nil {
		return nil, err
	}
	merged, keep, drop := absorbZones(rows, start, end)
	var saved *db.VideoProcessingDeadzone
	if keep == nil {
		saved, err = q.InsertProcessingDeadzone(ctx, &db.InsertProcessingDeadzoneParams{
			VideoID: videoID, StartSeconds: merged.Start, EndSeconds: merged.End,
		})
		if err != nil {
			return nil, err
		}
	} else {
		if err = q.UpdateProcessingDeadzone(ctx, &db.UpdateProcessingDeadzoneParams{
			StartSeconds: merged.Start, EndSeconds: merged.End, ID: keep.ID, VideoID: videoID,
		}); err != nil {
			return nil, err
		}
		if len(drop) > 0 {
			if err = q.DeleteProcessingDeadzonesByIDs(ctx, &db.DeleteProcessingDeadzonesByIDsParams{VideoID: videoID, Ids: drop}); err != nil {
				return nil, err
			}
		}
		saved = &db.VideoProcessingDeadzone{ID: keep.ID, VideoID: videoID, StartSeconds: merged.Start, EndSeconds: merged.End}
	}
	if err = markOpenCoverage(ctx, q, videoID, merged); err != nil {
		return nil, err
	}
	return saved, nil
}

func absorbZones(rows []*db.VideoProcessingDeadzone, start, end float64) (Span, *db.VideoProcessingDeadzone, []pgtype.UUID) {
	merged := Span{Start: start, End: end}
	var keep *db.VideoProcessingDeadzone
	var drop []pgtype.UUID
	for _, row := range rows {
		if row == nil || !(row.EndSeconds > row.StartSeconds) {
			continue
		}
		if row.StartSeconds > end+absorbSlack || start > row.EndSeconds+absorbSlack {
			continue
		}
		if row.StartSeconds < merged.Start {
			merged.Start = row.StartSeconds
		}
		if row.EndSeconds > merged.End {
			merged.End = row.EndSeconds
		}
		if keep == nil {
			keep = row
			continue
		}
		drop = append(drop, row.ID)
	}
	return merged, keep, drop
}

func markOpenCoverage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, zone Span) error {
	rows, err := q.ListTranscriptsForTrim(ctx, videoID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		ranges, err := ParseCoverage(row.Coverage)
		if err != nil {
			return err
		}
		if len(ranges) == 0 {
			continue
		}
		ranges = MergePairs(append(ranges, [2]float64{zone.Start, zone.End}))
		raw, err := json.Marshal(ranges)
		if err != nil {
			return err
		}
		if err = q.SetTranscriptCoverage(ctx, &db.SetTranscriptCoverageParams{Coverage: raw, VideoID: videoID, Lang: row.Lang}); err != nil {
			return err
		}
	}
	return nil
}

// Remove deletes one skip range. Saved captions and speakers stay.
// An in-progress transcript can fill the range again. A finished transcript
// is not reopened.
func Remove(ctx context.Context, q *db.Queries, videoID, zoneID pgtype.UUID, duration float64) (Span, error) {
	if q == nil {
		return Span{}, fmt.Errorf("database is unavailable")
	}
	if _, err := q.LockVideoForContext(ctx, videoID); err != nil {
		return Span{}, err
	}
	rows, err := q.ListProcessingDeadzones(ctx, videoID)
	if err != nil {
		return Span{}, err
	}
	var zone *db.VideoProcessingDeadzone
	for _, row := range rows {
		if row != nil && row.ID == zoneID {
			zone = row
			break
		}
	}
	if zone == nil {
		return Span{}, fmt.Errorf("that skip could not be found")
	}
	n, err := q.DeleteProcessingDeadzone(ctx, &db.DeleteProcessingDeadzoneParams{ID: zoneID, VideoID: videoID})
	if err != nil {
		return Span{}, err
	}
	if n == 0 {
		return Span{}, fmt.Errorf("that skip could not be found")
	}
	span := Span{Start: zone.StartSeconds, End: zone.EndSeconds}
	if err = punchPartialCoverage(ctx, q, videoID, span, duration); err != nil {
		return Span{}, err
	}
	return span, nil
}

func punchPartialCoverage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, zone Span, duration float64) error {
	rows, err := q.ListTranscriptsForTrim(ctx, videoID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		ranges, err := ParseCoverage(row.Coverage)
		if err != nil {
			return err
		}
		if len(ranges) == 0 || coverageLooksFinished(ranges, duration) {
			continue
		}
		next := Subtract(ranges, zone)
		if next == nil {
			next = [][2]float64{}
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err = q.SetTranscriptCoverage(ctx, &db.SetTranscriptCoverageParams{Coverage: raw, VideoID: videoID, Lang: row.Lang}); err != nil {
			return err
		}
	}
	return nil
}

func coverageLooksFinished(ranges [][2]float64, duration float64) bool {
	if duration <= 0 {
		return true
	}
	return contiguous(ranges) >= duration-1
}

// Trim saves the range and deletes captions, chapters, speaker turns, sound events,
// visual samples, face samples, and speech scores inside it.
// The caller owns the transaction. The video file stays.
func Trim(ctx context.Context, q *db.Queries, videoID pgtype.UUID, start, end, duration float64) (TrimResult, error) {
	if q == nil {
		return TrimResult{}, fmt.Errorf("database is unavailable")
	}
	if _, err := q.LockVideoForContext(ctx, videoID); err != nil {
		return TrimResult{}, err
	}
	saved, err := saveLocked(ctx, q, videoID, start, end, duration)
	if err != nil {
		return TrimResult{}, err
	}
	zone := Span{Start: saved.StartSeconds, End: saved.EndSeconds}
	result := TrimResult{Start: zone.Start, End: zone.End}
	result.CuesRemoved, err = trimTranscripts(ctx, q, videoID, zone, duration)
	if err != nil {
		return TrimResult{}, err
	}
	result.TurnsRemoved, err = trimSpeakerTurns(ctx, q, videoID, zone)
	if err != nil {
		return TrimResult{}, err
	}
	result.ChaptersRemoved, err = trimChapters(ctx, q, videoID, []Span{zone})
	if err != nil {
		return TrimResult{}, err
	}
	result.EventsRemoved, result.VisualRemoved, result.FacesRemoved, result.SpeechRemoved, err = trimDetectedMedia(ctx, q, videoID, zone)
	if err != nil {
		return TrimResult{}, err
	}
	return result, nil
}

func trimDetectedMedia(ctx context.Context, q *db.Queries, videoID pgtype.UUID, zone Span) (events, visual, faces, speech int, err error) {
	args := &rangeArgs{VideoID: videoID, StartSeconds: zone.Start, EndSeconds: zone.End}
	if err = q.RetargetFaceRepresentativesInRange(ctx, args.retarget()); err != nil {
		return 0, 0, 0, 0, err
	}
	faces, err = execCount(q.DeleteFaceObservationsInRange(ctx, args.faces()))
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if _, err = q.DeleteFaceCorrectionsInRange(ctx, args.corrections()); err != nil {
		return 0, 0, 0, 0, err
	}
	visual, err = execCount(q.DeleteVisualEmbeddingsInRange(ctx, args.visual()))
	if err != nil {
		return 0, 0, 0, 0, err
	}
	events, err = execCount(q.DeleteMediaEventsOverlapping(ctx, args.events()))
	if err != nil {
		return 0, 0, 0, 0, err
	}
	speech, err = execCount(q.DeleteSpeechScoresOverlapping(ctx, args.speech()))
	return events, visual, faces, speech, err
}

// rangeArgs holds one trim interval. Each query has its own generated params type.
type rangeArgs struct {
	VideoID      pgtype.UUID
	StartSeconds float64
	EndSeconds   float64
}

func (a rangeArgs) retarget() *db.RetargetFaceRepresentativesInRangeParams {
	return &db.RetargetFaceRepresentativesInRangeParams{VideoID: a.VideoID, StartSeconds: a.StartSeconds, EndSeconds: a.EndSeconds}
}

func (a rangeArgs) faces() *db.DeleteFaceObservationsInRangeParams {
	return &db.DeleteFaceObservationsInRangeParams{VideoID: a.VideoID, StartSeconds: a.StartSeconds, EndSeconds: a.EndSeconds}
}

func (a rangeArgs) corrections() *db.DeleteFaceCorrectionsInRangeParams {
	return &db.DeleteFaceCorrectionsInRangeParams{VideoID: a.VideoID, StartSeconds: a.StartSeconds, EndSeconds: a.EndSeconds}
}

func (a rangeArgs) visual() *db.DeleteVisualEmbeddingsInRangeParams {
	return &db.DeleteVisualEmbeddingsInRangeParams{VideoID: a.VideoID, StartSeconds: a.StartSeconds, EndSeconds: a.EndSeconds}
}

func (a rangeArgs) events() *db.DeleteMediaEventsOverlappingParams {
	return &db.DeleteMediaEventsOverlappingParams{VideoID: a.VideoID, StartSeconds: a.StartSeconds, EndSeconds: a.EndSeconds}
}

func (a rangeArgs) speech() *db.DeleteSpeechScoresOverlappingParams {
	return &db.DeleteSpeechScoresOverlappingParams{VideoID: a.VideoID, StartSeconds: a.StartSeconds, EndSeconds: a.EndSeconds}
}

func execCount(n int64, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

func trimTranscripts(ctx context.Context, q *db.Queries, videoID pgtype.UUID, zone Span, duration float64) (int, error) {
	rows, err := q.ListTranscriptsForTrim(ctx, videoID)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, row := range rows {
		if row == nil {
			continue
		}
		kept, n, err := ClipCueJSON(row.Cues, []Span{zone})
		if err != nil {
			return 0, err
		}
		removed += n
		var cues []captions.Cue
		if len(kept) > 0 {
			if err = json.Unmarshal(kept, &cues); err != nil {
				return 0, err
			}
		}
		keptEnd := 0.0
		for _, cue := range cues {
			if cue.End > keptEnd {
				keptEnd = cue.End
			}
		}
		coverage, err := CoverageAfterTrim(row.Coverage, row.Cues, keptEnd, duration, zone)
		if err != nil {
			return 0, err
		}
		if _, err = q.SetTranscriptCuesAndCoverage(ctx, &db.SetTranscriptCuesAndCoverageParams{
			Text: captions.PlainText(cues), Cues: kept, Coverage: coverage, VideoID: videoID, Lang: row.Lang,
		}); err != nil {
			return 0, err
		}
	}
	if len(rows) > 0 {
		_ = db.NotifyVideoTranscript(ctx, q, videoID)
	}
	return removed, nil
}

func trimSpeakerTurns(ctx context.Context, q *db.Queries, videoID pgtype.UUID, zone Span) (int, error) {
	start := zone.Start
	if err := q.DeleteVoiceReferencesInRange(ctx, &db.DeleteVoiceReferencesInRangeParams{
		VideoID: videoID, EndSeconds: zone.End, StartSeconds: &start,
	}); err != nil {
		return 0, err
	}
	row, err := q.GetSpeakerTurns(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row == nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var turns []diarize.Turn
	if len(row.Turns) > 0 {
		if err = json.Unmarshal(row.Turns, &turns); err != nil {
			return 0, err
		}
	}
	kept, removed := clipTurns(turns, []Span{zone})
	raw, hash, err := hashTurns(kept)
	if err != nil {
		return 0, err
	}
	if hash == row.TurnHash {
		return removed, nil
	}
	if err = q.UpsertSpeakerTurns(ctx, &db.UpsertSpeakerTurnsParams{
		VideoID: videoID, Model: row.Model, Fingerprint: row.Fingerprint, Turns: raw,
		Source: row.Source, SourceFingerprint: row.SourceFingerprint, TurnHash: hash,
		AnalysisFingerprint: row.AnalysisFingerprint,
	}); err != nil {
		return 0, err
	}
	if err = RetargetTurnHash(ctx, q, videoID, row.SourceFingerprint, row.TurnHash, hash, speakerLabels(kept)); err != nil {
		return 0, err
	}
	return removed, nil
}

func clipTurns(turns []diarize.Turn, zones []Span) ([]diarize.Turn, int) {
	kept := make([]diarize.Turn, 0, len(turns))
	removed := 0
	for _, turn := range turns {
		start, end, ok := ClipSpan(turn.Start, turn.End, zones)
		if !ok {
			removed++
			continue
		}
		turn.Start, turn.End = start, end
		kept = append(kept, turn)
	}
	return kept, removed
}

func hashTurns(turns []diarize.Turn) ([]byte, string, error) {
	if turns == nil {
		turns = []diarize.Turn{}
	}
	if err := diarize.ValidateTurns(turns); err != nil {
		return nil, "", err
	}
	raw, err := json.Marshal(turns)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

func speakerLabels(turns []diarize.Turn) []string {
	seen := map[string]bool{}
	var out []string
	for _, turn := range turns {
		if turn.Speaker == "" || seen[turn.Speaker] {
			continue
		}
		seen[turn.Speaker] = true
		out = append(out, turn.Speaker)
	}
	return out
}

func trimChapters(ctx context.Context, q *db.Queries, videoID pgtype.UUID, zones []Span) (int, error) {
	rows, err := q.ListContextWindowSpans(ctx, videoID)
	if err != nil {
		return 0, err
	}
	dropped := map[string]bool{}
	removed := 0
	var shorts []*db.ListContextWindowSpansRow
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.Kind == "short" {
			shorts = append(shorts, row)
			continue
		}
		start, end, ok := ClipSpan(row.StartTs, row.EndTs, zones)
		if !ok {
			if err = q.DeleteContextWindow(ctx, row.ID); err != nil {
				return 0, err
			}
			dropped[row.ID.String()] = true
			removed++
			continue
		}
		if err = writeWindowSpan(ctx, q, row, start, end); err != nil {
			return 0, err
		}
	}
	for _, row := range shorts {
		if row.ParentID.Valid && dropped[row.ParentID.String()] {
			continue
		}
		if PointInside(row.StartTs, zones) {
			if err = q.DeleteContextWindow(ctx, row.ID); err != nil {
				return 0, err
			}
			continue
		}
		start, end, ok := ClipSpan(row.StartTs, row.EndTs, zones)
		if !ok {
			if err = q.DeleteContextWindow(ctx, row.ID); err != nil {
				return 0, err
			}
			continue
		}
		if err = writeWindowSpan(ctx, q, row, start, end); err != nil {
			return 0, err
		}
	}
	return removed, nil
}

func writeWindowSpan(ctx context.Context, q *db.Queries, row *db.ListContextWindowSpansRow, start, end float64) error {
	if start == row.StartTs && end == row.EndTs {
		return nil
	}
	if !(end > start) {
		return nil
	}
	return q.SetContextWindowSpan(ctx, &db.SetContextWindowSpanParams{StartTs: start, EndTs: end, ID: row.ID})
}

// RetargetTurnHash keeps speaker names attached to labels that still have turns.
// Labels that only existed inside the trimmed range are removed.
func RetargetTurnHash(ctx context.Context, q *db.Queries, videoID pgtype.UUID, sourceFingerprint, oldHash, newHash string, speakers []string) error {
	if q == nil || oldHash == "" || oldHash == newHash {
		return nil
	}
	if len(speakers) > 0 {
		if err := q.RetargetSpeakerIdentityHash(ctx, &db.RetargetSpeakerIdentityHashParams{
			NewHash: newHash, VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash, Speakers: speakers,
		}); err != nil {
			return err
		}
		if err := q.RetargetHiddenSpeakerHash(ctx, &db.RetargetHiddenSpeakerHashParams{
			NewHash: newHash, VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash, Speakers: speakers,
		}); err != nil {
			return err
		}
		if err := q.RetargetVoiceAutoMatchHash(ctx, &db.RetargetVoiceAutoMatchHashParams{
			NewHash: newHash, VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash, Speakers: speakers,
		}); err != nil {
			return err
		}
		if err := q.RetargetSpeakerRejectionHash(ctx, &db.RetargetSpeakerRejectionHashParams{
			NewHash: newHash, VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash, Speakers: speakers,
		}); err != nil {
			return err
		}
		if err := q.RetargetSpeakerProposalHash(ctx, &db.RetargetSpeakerProposalHashParams{
			NewHash: newHash, VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash, Speakers: speakers,
		}); err != nil {
			return err
		}
		if err := q.RetargetVoiceReferenceHash(ctx, &db.RetargetVoiceReferenceHashParams{
			NewHash: newHash, VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash, Speakers: speakers,
		}); err != nil {
			return err
		}
	}
	if err := q.DeleteSpeakerIdentityHash(ctx, &db.DeleteSpeakerIdentityHashParams{VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash}); err != nil {
		return err
	}
	if err := q.DeleteHiddenSpeakerHash(ctx, &db.DeleteHiddenSpeakerHashParams{VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash}); err != nil {
		return err
	}
	if err := q.DeleteVoiceAutoMatchHash(ctx, &db.DeleteVoiceAutoMatchHashParams{VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash}); err != nil {
		return err
	}
	if err := q.DeleteSpeakerRejectionHash(ctx, &db.DeleteSpeakerRejectionHashParams{VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash}); err != nil {
		return err
	}
	if err := q.DeleteSpeakerProposalHash(ctx, &db.DeleteSpeakerProposalHashParams{VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash}); err != nil {
		return err
	}
	return q.DeleteVoiceReferenceHash(ctx, &db.DeleteVoiceReferenceHashParams{VideoID: videoID, SourceFingerprint: sourceFingerprint, OldHash: oldHash})
}
