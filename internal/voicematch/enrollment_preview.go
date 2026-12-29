package voicematch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

const (
	MinimumEnrollmentSamples       = 3
	MinimumEnrollmentSpeechSeconds = 30.0
)

// EnrollmentPreview reports exactly the selected, clipped samples used by the worker.
type EnrollmentPreview struct {
	PersonID             pgtype.UUID
	Speaker              string
	Samples              int
	SpeechSeconds        float64
	StartSeconds         float64
	EndSeconds           float64
	SampleSpans          []SpeakerReelSnippet
	AlreadySaved         bool
	Status               string
	MinimumSamples       int
	MinimumSpeechSeconds float64
}

// ClipSpeakerSamples intersects the selected speaker's turns with a user range and
// chooses non-overlapping clean snippets through the shared reel selector.
func ClipSpeakerSamples(turns []analysistimeline.Turn, speaker string, start, end float64) []SpeakerReelSnippet {
	if !finiteSeconds(start) || !finiteSeconds(end) || start < 0 || end <= start {
		return nil
	}
	speaker = strings.TrimSpace(speaker)
	var clipped []analysistimeline.Turn
	for _, span := range soloEnrollmentSpans(turns, speaker, start, end) {
		for a := span.Start; span.End-a >= SpeakerReelMinSeconds; {
			b := math.Min(span.End, a+SpeakerReelMaxSeconds)
			clipped = append(clipped, analysistimeline.Turn{Start: a, End: b, Speaker: speaker})
			a = b + SpeakerReelGapSeconds + 0.001
		}
	}
	return PickSpeakerReel(clipped, speaker, SpeakerReelDefaultMax, nil)
}

func soloEnrollmentSpans(turns []analysistimeline.Turn, speaker string, start, end float64) []SpeakerReelSnippet {
	type boundary struct {
		time float64
		own  int
		peer int
	}
	var edges []boundary
	for _, turn := range turns {
		a, b := math.Max(start, turn.Start), math.Min(end, turn.End)
		if !finiteSeconds(a) || !finiteSeconds(b) || b <= a {
			continue
		}
		if !turn.Pooled && strings.TrimSpace(turn.Speaker) == speaker {
			edges = append(edges, boundary{time: a, own: 1}, boundary{time: b, own: -1})
		} else {
			edges = append(edges, boundary{time: a, peer: 1}, boundary{time: b, peer: -1})
		}
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].time < edges[j].time })
	var spans []SpeakerReelSnippet
	var own, peers int
	previous := start
	for _, edge := range edges {
		if edge.time > previous && own > 0 && peers == 0 {
			if n := len(spans); n > 0 && spans[n-1].End == previous {
				spans[n-1].End = edge.time
			} else {
				spans = append(spans, SpeakerReelSnippet{Start: previous, End: edge.time})
			}
		}
		own += edge.own
		peers += edge.peer
		previous = edge.time
	}
	return spans
}

func sampleSeconds(spans []SpeakerReelSnippet) float64 {
	total := 0.0
	for _, span := range spans {
		if finiteSeconds(span.Start) && finiteSeconds(span.End) && span.End > span.Start {
			total += span.End - span.Start
		}
	}
	return total
}
func finiteSeconds(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func validEnrollmentRange(start, end float64, spans []SpeakerReelSnippet) bool {
	return finiteSeconds(start) && finiteSeconds(end) && start >= 0 && end > start && len(spans) >= MinimumEnrollmentSamples && sampleSeconds(spans) >= MinimumEnrollmentSpeechSeconds
}
func sameSpeakerSamples(a, b []SpeakerReelSnippet) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(a[i].Start-b[i].Start) > 0.001 || math.Abs(a[i].End-b[i].End) > 0.001 {
			return false
		}
	}
	return true
}

// PrepareEnrollment validates the exact current manual mapping and preview range without writing or queueing work.
func PrepareEnrollment(ctx context.Context, dbc *db.DatabaseConnection, in EnrollmentInput) (EnrollmentPreview, error) {
	in.Speaker = strings.TrimSpace(in.Speaker)
	in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
	in.TurnHash = strings.TrimSpace(in.TurnHash)
	in.Eligibility = strings.TrimSpace(in.Eligibility)
	if dbc == nil || dbc.Pool == nil || !in.VideoID.Valid || !in.ExpectedPersonID.Valid || !in.ExpectedTenantID.Valid || in.Speaker == "" || utf8.RuneCountInString(in.Speaker) > 100 || in.SourceFingerprint == "" || in.TurnHash == "" || (in.Eligibility != "public_figure" && in.Eligibility != "consented") || !finiteSeconds(in.RangeStartSeconds) || !finiteSeconds(in.RangeEndSeconds) || in.RangeStartSeconds < 0 || in.RangeEndSeconds <= in.RangeStartSeconds {
		return EnrollmentPreview{}, ErrInvalidInput
	}
	var person pgtype.UUID
	var turnsJSON []byte
	var durationSeconds float64
	var alreadySaved bool
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).EnrollmentPreviewPrepareEnrollmentArgs(ctx, in.VideoID, in.SourceFingerprint, in.TurnHash, in.Speaker, in.ExpectedTenantID, in.RangeStartSeconds, in.RangeEndSeconds)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&person, v.PersonID); err != nil {
			return err
		}
		if err = sqlcAssign(&turnsJSON, v.Turns); err != nil {
			return err
		}
		if err = sqlcAssign(&durationSeconds, v.Column3); err != nil {
			return err
		}
		if err = sqlcAssign(&alreadySaved, v.Exists); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return EnrollmentPreview{}, ErrStale
	}
	if err != nil {
		return EnrollmentPreview{}, err
	}
	if person != in.ExpectedPersonID {
		return EnrollmentPreview{}, ErrStale
	}
	if durationSeconds > 0 && in.RangeEndSeconds > durationSeconds {
		return EnrollmentPreview{}, ErrInvalidInput
	}
	var turns []analysistimeline.Turn
	if err = json.Unmarshal(turnsJSON, &turns); err != nil {
		return EnrollmentPreview{}, fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err = analysistimeline.Validate(&analysistimeline.Timeline{Turns: turns}); err != nil {
		return EnrollmentPreview{}, fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	spans := ClipSpeakerSamples(turns, in.Speaker, in.RangeStartSeconds, in.RangeEndSeconds)
	status := StatusPartial
	if len(spans) >= MinimumEnrollmentSamples && sampleSeconds(spans) >= MinimumEnrollmentSpeechSeconds {
		status = StatusWouldEnroll
	}
	if alreadySaved {
		status = "already_saved"
	}
	return EnrollmentPreview{PersonID: person, Speaker: in.Speaker, Samples: len(spans), SpeechSeconds: sampleSeconds(spans), StartSeconds: in.RangeStartSeconds, EndSeconds: in.RangeEndSeconds, SampleSpans: spans, AlreadySaved: alreadySaved, Status: status, MinimumSamples: MinimumEnrollmentSamples, MinimumSpeechSeconds: MinimumEnrollmentSpeechSeconds}, nil
}
