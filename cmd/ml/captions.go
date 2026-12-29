package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	xtlang "golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	rewindlang "thirdcoast.systems/rewind/pkg/utils/language"
)

func ingestTranscriptFile(ctx context.Context, q *db.Queries, videoID pgtype.UUID, lang string, path string, explicitReplace bool) error {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("open captions: %w", err)
	}
	var doc *captions.Document
	languagePath := path
	if strings.EqualFold(filepath.Ext(path), ".json") {
		cues, parseErr := captions.ParseWhisperJSON(rawBytes)
		if parseErr != nil {
			return fmt.Errorf("parse whisper json: %w", parseErr)
		}
		doc = &captions.Document{Cues: cues}
		var vtt bytes.Buffer
		if err := captions.WriteVTT(&vtt, cues); err != nil {
			return err
		}
		rawBytes = vtt.Bytes()
		languagePath = strings.TrimSuffix(path, filepath.Ext(path)) + ".vtt"
		if err := os.WriteFile(languagePath, rawBytes, 0o644); err != nil {
			return err
		}
	} else {
		doc, err = captions.CleanFile(path)
		if err != nil {
			return fmt.Errorf("clean vtt: %w", err)
		}
	}
	text := captions.PlainText(doc.Cues)
	if captions.SilenceOnly(doc.Cues) {
		return captions.ErrSilenceOnly
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("empty transcript after parse")
	}
	if lang == "" || lang == "video" || lang == "captions" {
		lang = captions.LangFromFilename(languagePath)
	}
	parsedLang, err := xtlang.Parse(lang)
	if err != nil {
		parsedLang = xtlang.Und
	}
	cuesJSON, err := json.Marshal(doc.Cues)
	if err != nil {
		return fmt.Errorf("marshal cues: %w", err)
	}
	langTag := rewindlang.Tag(parsedLang)
	current, err := q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: videoID, Lang: langTag})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		current = nil
	}
	var duration float64
	if video, verr := q.GetVideoByID(ctx, videoID); verr != nil && !errors.Is(verr, pgx.ErrNoRows) {
		return verr
	} else if verr == nil && video != nil && video.DurationSeconds != nil {
		duration = float64(*video.DurationSeconds)
	}
	allow, reason := transcription.MayReplace(current, transcription.SourceWhisper, doc.Cues, duration, explicitReplace)
	if !allow {
		slog.Warn("transcript replace refused", "video_id", videoID.String(), "lang", parsedLang.String(), "source", transcription.SourceWhisper, "reason", reason)
		return nil
	}
	if err := q.UpsertVideoTranscript(ctx, &db.UpsertVideoTranscriptParams{
		VideoID: videoID,
		Lang:    langTag,
		Format:  "vtt",
		Text:    text,
		Raw:     string(rawBytes),
		Cues:    cuesJSON,
		Source:  transcription.SourceWhisper,
	}); err != nil {
		return err
	}
	transcription.LogPrimarySlivers(videoID.String(), parsedLang.String(), transcription.SourceWhisper, doc.Cues)
	return ingest.RecordTranscriptCoverage(ctx, q, videoID, doc.Cues)
}

func loadTranscriptCues(ctx context.Context, q *db.Queries, videoID pgtype.UUID) ([]captions.Cue, string, error) {
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil || tr == nil {
		return nil, "", fmt.Errorf("no transcript")
	}
	cues, err := captions.CuesFromStoredTranscript(tr.Cues, tr.Raw)
	if err != nil {
		return nil, "", err
	}
	return cues, tr.Text, nil
}
