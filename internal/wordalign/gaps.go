package wordalign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	rewindlang "thirdcoast.systems/rewind/pkg/utils/language"
)

// ErrMoreWordGaps requests a normal worker yield after publishing a chunk.
var ErrMoreWordGaps = errors.New("word timing checkpoint saved")

const alignmentBatchSize = 100

type alignmentProgress struct {
	NextCue    int `json:"next_cue"`
	CueCount   int `json:"cue_count"`
	Unresolved int `json:"unresolved_cues"`
}

// selectGaps bounds work by eligible cues, even when a whole chunk has no
// usable placements. Recheck earlier failures on the last chunk to avoid
// losing them or repeatedly scheduling the same unalignable prefix.
func (t *Transcript) selectGaps(start, end float64, options censor.Options, cursor int, bounded bool) (next, earlier int) {
	eligible := func(cue censor.RichCue) bool {
		return (end <= start || (cue.End > start && cue.Start < end)) && censor.CueNeedsAlignment(cue, options)
	}
	inference := 0
	for i := cursor; i < len(t.Cues); i++ {
		// Collect all exact rolling-caption candidates in the first
		// chunk. They never call the model. Recount leftovers on the
		// final chunk, without reattempting them on every yield.
		if bounded && t.displayEcho(i) {
			if eligible(t.Cues[i]) {
				if cursor == 0 {
					t.Align[i] = struct{}{}
				} else {
					earlier++
				}
			}
			continue
		}
		if next != 0 || !eligible(t.Cues[i]) {
			continue
		}
		if bounded && inference == alignmentBatchSize {
			next = i
			if cursor > 0 {
				return next, 0
			}
			continue
		}
		inference++
		t.Align[i] = struct{}{}
	}
	if next > 0 {
		return next, 0
	}
	for _, cue := range t.Cues[:cursor] {
		if eligible(cue) {
			earlier++
		}
	}
	return 0, earlier
}

// AlignVideoWordGaps timestamps existing cue text for one source video.
// end <= start selects the whole transcript. Cue text is kept. A cue whose
// flagged words are already timed is left alone. jobID, when valid, stores
// the previous transcript in the same transaction as the word update.
// The returned count is the number of cues sent to alignment.
//
// The aligner is the WhisperX client from the environment. Playback uses a
// shorter request cap because a proxy is waiting; this job is not that path.
func AlignVideoWordGaps(ctx context.Context, dbc *db.DatabaseConnection, videoID, jobID pgtype.UUID, start, end float64, options censor.Options) (int, error) {
	return alignWordGaps(ctx, dbc, videoID, jobID, pgtype.UUID{}, nil, start, end, options)
}

func AlignLeasedWordGaps(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, start, end float64, options censor.Options) (int, error) {
	if job == nil || !job.LeaseToken.Valid {
		return 0, fmt.Errorf("word timing repair requires an active lease")
	}
	return alignWordGaps(ctx, dbc, job.VideoID, job.ID, job.LeaseToken, job.Checkpoint, start, end, options)
}

func alignWordGaps(ctx context.Context, dbc *db.DatabaseConnection, videoID, jobID, lease pgtype.UUID, checkpoint []byte, start, end float64, options censor.Options) (int, error) {
	if dbc == nil || dbc.Pool == nil || !videoID.Valid {
		return 0, fmt.Errorf("alignment needs a video")
	}
	if !options.Enabled {
		options.Enabled = true
	}
	options.Normalize()
	readTx, err := dbc.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, err
	}
	video := uuid.UUID(videoID.Bytes).String()
	transcript, err := Load(ctx, readTx, video)
	if err != nil {
		_ = readTx.Rollback(ctx)
		return 0, err
	}
	if err = readTx.Commit(ctx); err != nil {
		return 0, err
	}
	if transcript == nil || len(transcript.Cues) == 0 {
		return 0, fmt.Errorf("censor alignment: source transcript %s has no cues", video)
	}
	cursor := 0
	var saved alignmentProgress
	if lease.Valid {
		if json.Unmarshal(checkpoint, &saved) == nil && saved.NextCue > 0 && saved.NextCue < len(transcript.Cues) {
			cursor = saved.NextCue
		}
	}
	next, earlier := transcript.selectGaps(start, end, options, cursor, lease.Valid)
	if len(transcript.Align) == 0 {
		if earlier == 0 {
			return 0, nil
		}
		// A concurrent repair may have completed the tail. Revisit any
		// remaining prefix instead of treating the stale cursor as success.
		cursor = 0
		next, earlier = transcript.selectGaps(start, end, options, cursor, lease.Valid)
	}
	client := alignment.FromEnv()
	for i := range transcript.Align {
		if lease.Valid && transcript.displayEcho(i) {
			continue
		}
		if err := client.WaitReady(ctx); err != nil {
			return 0, fmt.Errorf("censor alignment service is not ready: %w", err)
		}
		break
	}
	aligned, remaining := alignCues(ctx, client, transcript, options, lease.Valid)
	if remaining != nil && aligned == 0 {
		// Only verified cue-level failures can advance the cursor. Service
		// outages and cancellations retry this same chunk.
		if !lease.Valid || !(errors.Is(remaining, ErrUnconfirmedWord) || isContextRetryableErr(remaining)) {
			return 0, remaining
		}
	}
	if aligned > 0 {
		if err := SameText(transcript.BaseRaw, transcript.Aligned); err != nil {
			return 0, err
		}
	}
	if next > 0 {
		if cursor > 0 {
			earlier = saved.Unresolved
		}
		remaining = ErrMoreWordGaps
	} else if earlier > 0 && remaining == nil {
		remaining = fmt.Errorf("%w: %d earlier cues unresolved after alignment pass", ErrUnconfirmedWord, earlier)
	}
	writeTx, err := dbc.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer writeTx.Rollback(ctx)
	q := db.New(writeTx)
	if lease.Valid {
		if _, err := q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: jobID, LeaseToken: lease}); err != nil {
			return 0, err
		}
	}
	if _, err := q.LockVideoForContext(ctx, videoID); err != nil {
		return 0, err
	}
	if err := q.LockTranscriptRepair(ctx, videoID); err != nil {
		return 0, err
	}
	// The cue CAS alone cannot detect a changed language selection, text
	// correction outside the cue array, or replacement source media.
	current, err := loadSource(ctx, q, videoID)
	if err != nil {
		return 0, err
	}
	if !transcript.sameSource(current) {
		return 0, errors.New("censor alignment: source or transcript changed during repair")
	}
	if lease.Valid {
		progress := alignmentProgress{NextCue: next, CueCount: len(transcript.Cues), Unresolved: earlier + len(transcript.Align) - aligned}
		data, err := json.Marshal(progress)
		if err != nil {
			return 0, err
		}
		n, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{ID: jobID, LeaseToken: lease, Checkpoint: data})
		if err != nil {
			return 0, err
		}
		if n != 1 {
			return 0, errors.New("word timing repair lost its lease")
		}
	}
	if aligned > 0 {
		if jobID.Valid {
			parsed, err := language.Parse(transcript.StoredLang)
			if err != nil {
				return 0, fmt.Errorf("censor alignment: language %s: %w", transcript.Lang, err)
			}
			if err := q.BackupTranscriptRepair(ctx, &db.BackupTranscriptRepairParams{
				JobID: jobID, VideoID: videoID, Lang: rewindlang.Tag(parsed),
			}); err != nil {
				return 0, err
			}
			// The insert can affect zero rows. On a retry the first snapshot
			// must still describe this video and transcript, before any patches.
			backup, err := q.TranscriptRepairBackup(ctx, &db.TranscriptRepairBackupParams{JobID: jobID, VideoID: videoID})
			if err != nil {
				return 0, fmt.Errorf("censor alignment: verify backup: %w", err)
			}
			if err := transcript.verifyBackup(backup.Transcript); err != nil {
				return 0, err
			}
		}
		command, err := q.CensorAlignmentAlignExportCensorCuesArgs(ctx, transcript.ID, transcript.Aligned, transcript.BaseRaw)
		if err != nil {
			return 0, fmt.Errorf("censor alignment: persist transcript %s: %w", uuid.UUID(transcript.ID.Bytes).String(), err)
		}
		if command != 1 {
			return 0, fmt.Errorf("censor alignment: transcript %s changed during alignment; retry", uuid.UUID(transcript.ID.Bytes).String())
		}
		if remaining != nil {
			if err := q.CheckpointAlignmentFingerprint(ctx, &db.CheckpointAlignmentFingerprintParams{
				ID: jobID, VideoID: videoID, LeaseToken: lease,
			}); err != nil {
				return 0, fmt.Errorf("checkpoint alignment fingerprint: %w", err)
			}
		}
	}
	if err := writeTx.Commit(ctx); err != nil {
		return 0, err
	}
	// A partial repair still returns an error so retries re-read the
	// transcript and process only the remaining gaps.
	return aligned, remaining
}

// Load reads one source video's transcript for alignment. An empty repaired
// cue list falls back to the primary transcript.
func Load(ctx context.Context, tx pgx.Tx, videoID string) (*Transcript, error) {
	q := db.New(tx)
	var id pgtype.UUID
	if err := id.Scan(videoID); err != nil {
		return nil, fmt.Errorf("censor alignment: invalid video ID %q: %w", videoID, err)
	}
	source, err := loadSource(ctx, q, id)
	if err != nil {
		return nil, err
	}
	source.Cues, err = censor.LoadRich(source.BaseRaw)
	if err != nil {
		return nil, fmt.Errorf("censor alignment: parse transcript %s: %w", videoID, err)
	}
	source.Align = map[int]struct{}{}
	return source, nil
}

func loadSource(ctx context.Context, q *db.Queries, id pgtype.UUID) (*Transcript, error) {
	videoID := uuid.UUID(id.Bytes).String()
	video, err := q.GetVideoByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("censor alignment: source video %s: %w", videoID, err)
	}
	row, err := q.GetRepairedVideoTranscript(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = q.GetVideoTranscript(ctx, id)
	}
	if err != nil {
		return nil, fmt.Errorf("censor alignment: source transcript %s: %w", videoID, err)
	}
	if len(row.Cues) == 0 {
		primary, primaryErr := q.GetVideoTranscript(ctx, id)
		if primaryErr != nil && !errors.Is(primaryErr, pgx.ErrNoRows) {
			return nil, fmt.Errorf("censor alignment: primary transcript %s: %w", videoID, primaryErr)
		}
		if primary != nil && len(primary.Cues) > 0 {
			row = primary
		}
	}
	path := ""
	if video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	mediaStamp := ""
	if info, statErr := os.Stat(path); statErr == nil {
		mediaStamp = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	return &Transcript{
		VideoID: videoID, Path: path, Lang: alignmentBaseLanguage(language.Tag(row.Lang)), StoredLang: language.Tag(row.Lang).String(), ID: row.ID,
		BaseRaw: row.Cues, storedText: row.Text, sourceKind: row.Source, rawVTT: row.Raw,
		MediaStamp: mediaStamp,
	}, nil
}

func (t *Transcript) sameSource(current *Transcript) bool {
	return t.ID == current.ID && t.VideoID == current.VideoID &&
		t.StoredLang == current.StoredLang && t.storedText == current.storedText &&
		t.Path == current.Path && t.MediaStamp == current.MediaStamp &&
		t.sourceKind == current.sourceKind && t.rawVTT == current.rawVTT &&
		bytes.Equal(t.BaseRaw, current.BaseRaw)
}

func (t *Transcript) verifyBackup(raw []byte) error {
	var saved struct {
		ID      string          `json:"id"`
		VideoID string          `json:"video_id"`
		Lang    string          `json:"lang"`
		Text    string          `json:"text"`
		Cues    json.RawMessage `json:"cues"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return fmt.Errorf("censor alignment: invalid backup: %w", err)
	}
	if saved.ID != uuid.UUID(t.ID.Bytes).String() || saved.VideoID != t.VideoID ||
		saved.Lang != t.StoredLang || saved.Text != t.storedText || len(saved.Cues) == 0 || saved.Cues[0] != '[' {
		return errors.New("censor alignment: backup does not match source transcript")
	}
	return nil
}

func alignmentBaseLanguage(tag language.Tag) string {
	if tag == language.Und {
		return ""
	}
	base, conf := tag.Base()
	if conf == language.No {
		return ""
	}
	code := strings.ToLower(strings.TrimSpace(base.String()))
	if code == "und" {
		return ""
	}
	return code
}

// SameText reports whether two cue payloads still carry the same cue text.
func SameText(before, after []byte) error {
	left, err := cueTextList(before)
	if err != nil {
		return err
	}
	right, err := cueTextList(after)
	if err != nil {
		return err
	}
	if len(left) != len(right) {
		return fmt.Errorf("censor alignment changed the cue count")
	}
	for i := range left {
		if left[i] != right[i] {
			return fmt.Errorf("censor alignment changed cue %d text", i)
		}
	}
	return nil
}

func cueTextList(raw []byte) ([]string, error) {
	var cues []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &cues); err != nil {
		return nil, err
	}
	out := make([]string, len(cues))
	for i, cue := range cues {
		out[i] = cue.Text
	}
	return out, nil
}
