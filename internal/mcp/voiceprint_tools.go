package mcp

import (
	"context"
	"errors"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicematch"
)

// registerVoiceprintTools adds enroll_voiceprint, list_voiceprints, and relabel_speakers.
// The parent wires this into NewServer.
func registerVoiceprintTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	registerVoiceprintHandlers(srv, voicematch.NewDBStore(dbc))
}

func registerVoiceprintHandlers(srv *mcpsdk.Server, store voicematch.Store) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "enroll_voiceprint",
		Description: "Enroll one person's resemblyzer voice profile from one diarized speaker on one video. A show creator cannot be enrolled. A different manual label is refused. Default enrollment needs at least 3 samples and 12 seconds. Optional sample_spans selects solo speech for a current manual identity with an enabled eligible profile and requests reference extraction. Requires mcp:write. dry_run writes nothing.",
	}, enrollVoiceprint(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_voiceprints",
		Description: "List resemblyzer voice profiles, optionally filtered by person_id. One row per person. Read-only. An empty list is fine.",
	}, listVoiceprints(store))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "relabel_speakers",
		Description: "Score one diarization speaker on one video against enrolled resemblyzer voice profiles. person_id is optional: when omitted, return the top candidates with score and margin and the label the existing 0.85/0.10 rule would apply; an unambiguous match is stored only when dry_run is false. A manual name stays. The label is not copied to another video. Requires mcp:write. dry_run writes nothing.",
	}, relabelSpeakers(store))
}

type enrollVoiceprintArgs struct {
	AssembleFragments bool                    `json:"assemble_fragments,omitempty" jsonschema:"For short replies, allow 1.75 to 8 seconds per span and up to 24 spans. Requires sample_spans with at least 30 seconds after trimming 0.15 seconds per edge. Extraction still requires 30 seconds of consistent voiced audio."`
	SampleSpans       []voicematch.SampleSpan `json:"sample_spans,omitempty" jsonschema:"Sorted non-overlapping solo intervals in source seconds. Defaults to 3 to 8 seconds each, at most 16 intervals and at least 30 seconds total. See assemble_fragments for short replies."`
	PersonID          string                  `json:"person_id" jsonschema:"Person UUID. Not a show creator."`
	VideoID           string                  `json:"video_id" jsonschema:"Video UUID"`
	Speaker           string                  `json:"speaker,omitempty" jsonschema:"Diarized speaker label, such as speaker_3. Optional when speaker_id is set."`
	SpeakerID         string                  `json:"speaker_id,omitempty" jsonschema:"Diarized speaker label. Optional when speaker is set."`
	DryRun            bool                    `json:"dry_run,omitempty" jsonschema:"Measure the same span and do not write"`
}

type listVoiceprintArgs struct {
	PersonID string `json:"person_id,omitempty" jsonschema:"Optional person UUID. Omit to list every profile."`
}

type relabelSpeakerArgs struct {
	PersonID  string `json:"person_id,omitempty" jsonschema:"Optional person UUID to apply. Omit to score all enrolled profiles and use the existing unambiguous-match rule."`
	VideoID   string `json:"video_id" jsonschema:"Video UUID. The label is not copied onto another video."`
	Speaker   string `json:"speaker,omitempty" jsonschema:"Diarized speaker label. Optional when speaker_id is set."`
	SpeakerID string `json:"speaker_id,omitempty" jsonschema:"Diarized speaker label. Optional when speaker is set."`
	DryRun    bool   `json:"dry_run,omitempty" jsonschema:"Return the turns that would change and do not write"`
}

func enrollVoiceprint(store voicematch.Store) func(context.Context, *mcpsdk.CallToolRequest, *enrollVoiceprintArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *enrollVoiceprintArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, errors.New("person_id is required")
		}
		if _, err := parseUUID(args.PersonID); err != nil {
			return nil, nil, err
		}
		if _, err := parseUUID(args.VideoID); err != nil {
			return nil, nil, err
		}
		speaker, err := oneSpeaker(args.Speaker, args.SpeakerID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireVoiceprintStore(store); err != nil {
			return nil, nil, err
		}
		result, err := store.Enroll(ctx, voicematch.EnrollRequest{
			SampleSpans: args.SampleSpans, AssembleFragments: args.AssembleFragments,
			PersonID: strings.TrimSpace(args.PersonID),
			VideoID:  args.VideoID,
			Speaker:  speaker,
			ActorID:  actorID(ctx),
			DryRun:   args.DryRun,
		})
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{
			"status":                 result.Status,
			"dry_run":                args.DryRun,
			"enrolled":               result.Status == voicematch.StatusEnrolled,
			"person_id":              args.PersonID,
			"video_id":               args.VideoID,
			"speaker_id":             speaker,
			"model":                  voicematch.Model,
			"sample_count":           result.SampleCount,
			"speech_seconds":         result.SpeechSeconds,
			"minimum_samples":        result.MinimumSamples,
			"minimum_speech_seconds": result.MinimumSpeechSeconds,
		}
		if args.SampleSpans != nil {
			body["sample_spans"] = args.SampleSpans
		}
		if result.ReferenceID != "" {
			body["reference_id"] = result.ReferenceID
			body["transcript_hash"] = result.TranscriptHash
		}
		if result.Name != "" {
			body["name"] = result.Name
		}
		if result.Status == voicematch.StatusEnrolled || result.Status == voicematch.StatusWouldEnroll {
			body["voiceprint_id"] = result.VoiceprintID
			body["version"] = result.Version
			body["videos"] = result.Videos
		}
		return jsonResult(body)
	}
}

func listVoiceprints(store voicematch.Store) func(context.Context, *mcpsdk.CallToolRequest, *listVoiceprintArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listVoiceprintArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &listVoiceprintArgs{}
		}
		if strings.TrimSpace(args.PersonID) != "" {
			if _, err := parseUUID(args.PersonID); err != nil {
				return nil, nil, err
			}
		}
		if err := requireVoiceprintStore(store); err != nil {
			return nil, nil, err
		}
		list, err := store.List(ctx, args.PersonID)
		if err != nil {
			return nil, nil, err
		}
		views := make([]map[string]any, 0, len(list))
		for _, item := range list {
			videos := item.Videos
			if videos == nil {
				videos = []string{}
			}
			view := map[string]any{
				"voiceprint_id":  item.ID,
				"person_id":      item.PersonID,
				"name":           item.Name,
				"model":          item.Model,
				"sample_count":   item.SampleCount,
				"speech_seconds": item.SpeechSeconds,
				"videos":         videos,
				"version":        item.Version,
			}
			if item.UpdatedAt != "" {
				view["updated_at"] = item.UpdatedAt
			}
			views = append(views, view)
		}
		return jsonResult(map[string]any{"voiceprints": views})
	}
}

func relabelSpeakers(store voicematch.Store) func(context.Context, *mcpsdk.CallToolRequest, *relabelSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *relabelSpeakerArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, errors.New("video_id is required")
		}
		if _, err := parseUUID(args.VideoID); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(args.PersonID) != "" {
			if _, err := parseUUID(args.PersonID); err != nil {
				return nil, nil, err
			}
		}
		speaker, err := oneSpeaker(args.Speaker, args.SpeakerID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireVoiceprintStore(store); err != nil {
			return nil, nil, err
		}
		result, err := store.Relabel(ctx, voicematch.RelabelRequest{
			PersonID: strings.TrimSpace(args.PersonID),
			VideoID:  args.VideoID,
			Speaker:  speaker,
			DryRun:   args.DryRun,
		})
		if err != nil {
			return nil, nil, err
		}
		turns := make([]map[string]any, 0, len(result.Turns))
		for _, turn := range result.Turns {
			turns = append(turns, map[string]any{
				"video_id":   args.VideoID,
				"speaker_id": turn.Speaker,
				"start":      turn.Start,
				"end":        turn.End,
			})
		}
		body := map[string]any{
			"status":        result.Status,
			"dry_run":       args.DryRun,
			"stored":        result.Stored,
			"would_label":   result.WouldLabel,
			"video_id":      args.VideoID,
			"speaker_id":    speaker,
			"model":         voicematch.Model,
			"turns":         turns,
			"changed_count": len(turns),
		}
		if result.PersonID != "" {
			body["person_id"] = result.PersonID
		}
		if result.Reason != "" {
			body["reason"] = result.Reason
		}
		if result.Score != 0 {
			body["score"] = result.Score
			body["margin"] = result.Margin
		}
		if len(result.Candidates) > 0 {
			candidates := make([]map[string]any, 0, len(result.Candidates))
			for _, candidate := range result.Candidates {
				candidates = append(candidates, map[string]any{
					"person_id": candidate.PersonID,
					"name":      candidate.Name,
					"score":     candidate.Score,
					"margin":    candidate.Margin,
				})
			}
			body["candidates"] = candidates
		}
		return jsonResult(body)
	}
}

func oneSpeaker(speaker, speakerID string) (string, error) {
	speaker = strings.TrimSpace(speaker)
	speakerID = strings.TrimSpace(speakerID)
	if speaker == "" {
		speaker = speakerID
	}
	if speaker == "" {
		return "", errors.New("speaker is required")
	}
	if speakerID != "" && speaker != speakerID {
		return "", errors.New("speaker does not match speaker_id")
	}
	return speaker, nil
}

func actorID(ctx context.Context) string {
	tok := tokenFrom(ctx)
	if tok == nil || !tok.UserID.Valid {
		return ""
	}
	return uuidString(tok.UserID)
}

func requireVoiceprintStore(store voicematch.Store) error {
	if store == nil {
		return voicematch.ErrDatabaseUnavailable
	}
	return nil
}
