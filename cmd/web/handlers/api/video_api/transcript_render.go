package video_api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/fileserver"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// transcriptPagePayload is the scroll-append body. The first view is still
// the Datastar SSE patch; this JSON form is one later page of cue rows.
type transcriptPagePayload struct {
	Cursor  string `json:"cursor"`
	Offset  string `json:"offset"`
	HasMore bool   `json:"has_more"`
	HasPrev bool   `json:"has_prev"`
	HTML    string `json:"html"`
}

// HandleTranscriptRender returns one page of transcript cues.
//
// Query: cursor (cue offset, default 0) and page_size (default 80, cap 200).
// The next page is the same path with the returned cursor.
// A cursor past the end returns no cues and has_more false.
// Datastar's first GET (Accept includes text/event-stream) patches the list.
// The page-append helper sends Accept: application/json and appends html.
func HandleTranscriptRender(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return echo.NewHTTPError(401, "unauthorized")
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		cursor := parseTranscriptCursor(c.QueryParam("cursor"))
		pageSize := parseTranscriptPageSize(c.QueryParam("page_size"))

		cues, err := loadTranscriptCues(ctx, dbc, videoUUID)
		if err != nil {
			return echo.NewHTTPError(500, "could not load transcript")
		}
		identityState, verified, speakerStatus, _ := verifiedTranscriptIdentity(ctx, dbc, video, "")
		// The diarization row is one document. Color and badges use only the
		// turns that overlap this page, then the rest of the list is dropped.
		at, atSet := parseTranscriptAt(c.QueryParam("at"))
		var page transcriptPage
		if atSet {
			page = transcriptWindowAround(cues, identityState.Turns, at, pageSize)
		} else {
			page = transcriptWindow(cues, identityState.Turns, cursor, pageSize)
		}
		identityState.Turns = nil
		var colors map[string]string
		if verified {
			colors = speakerStateColors(ctx, dbc, identityState)
		}
		pageCues := decorateTranscriptPage(page, identityState, verified, speakerStatus, colors)

		if wantsTranscriptJSON(c) {
			body, err := renderTranscriptCueRows(ctx, pageCues, speakerStatus)
			if err != nil {
				return err
			}
			return c.JSON(200, transcriptPagePayload{
				Cursor:  strconv.Itoa(page.Cursor),
				Offset:  strconv.Itoa(page.Offset),
				HasMore: page.HasMore,
				HasPrev: page.HasPrev,
				HTML:    body,
			})
		}

		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if cursor == 0 || atSet {
			if err := patchTranscriptList(sse, pageCues, speakerStatus); err != nil {
				return err
			}
		} else {
			body, err := renderTranscriptCueRows(ctx, pageCues, speakerStatus)
			if err != nil {
				return err
			}
			if body != "" {
				if err := sse.PatchElements(body, datastar.WithSelector("#transcript-list-inner"), datastar.WithModeAppend()); err != nil {
					return err
				}
			}
		}
		if err := sse.PatchElements(transcriptPageStateElement(page), datastar.WithSelectorID("transcript-page-state")); err != nil {
			return err
		}
		return sse.MarshalAndPatchSignals(map[string]any{
			"transcriptCursor":  strconv.Itoa(page.Cursor),
			"transcriptHasMore": page.HasMore,
		})
	}
}

// wantsTranscriptJSON is the scroll-append fetch. Datastar also lists
// application/json, but it always asks for text/event-stream first.
func wantsTranscriptJSON(c echo.Context) bool {
	accept := c.Request().Header.Get("Accept")
	if strings.Contains(accept, "text/event-stream") {
		return false
	}
	return strings.Contains(accept, "application/json")
}

func decorateTranscriptPage(page transcriptPage, state speakeridentity.State, verified bool, speakerStatus string, colors map[string]string) []components.TranscriptCue {
	cues := page.Cues
	if speakerStatus != "missing" && speakerStatus != "invalid" {
		cues = colorTranscriptCues(cues, page.Turns)
	}
	if verified {
		state.Turns = page.Turns
		cues = transcriptSpeakerBadges(cues, state, colors)
		applyPrimarySpeakerColor(cues)
	}
	return cues
}

// applyPrimarySpeakerColor lets a stored person color replace the hashed swatch.
// The badge is matched after transcriptSpeakerBadges; an unsafe color is left alone.
func applyPrimarySpeakerColor(cues []components.TranscriptCue) {
	for i := range cues {
		label := strings.TrimSpace(cues[i].PrimarySpeaker)
		if label == "" {
			continue
		}
		for _, badge := range cues[i].Speakers {
			if !strings.EqualFold(strings.TrimSpace(badge.Speaker), label) {
				continue
			}
			if color := components.SafeSpeakerColor(badge.Color); color != "" {
				cues[i].SpeakerColor = color
			}
			break
		}
	}
}

func renderTranscriptCueRows(ctx context.Context, cues []components.TranscriptCue, speakerStatus string) (string, error) {
	if len(cues) == 0 {
		return "", nil
	}
	var buf bytes.Buffer
	for _, cue := range cues {
		if speakerStatus != "" && speakerStatus != "succeeded" {
			cue.Speakers = nil
		}
		if err := components.TranscriptCueRow(cue).Render(ctx, &buf); err != nil {
			return "", err
		}
	}
	return buf.String(), nil
}

func transcriptPageStateElement(page transcriptPage) string {
	more := "false"
	if page.HasMore {
		more = "true"
	}
	prev := "false"
	if page.HasPrev {
		prev = "true"
	}
	return fmt.Sprintf(
		`<div id="transcript-page-state" data-transcript-cursor="%s" data-transcript-offset="%s" data-transcript-has-more="%s" data-transcript-has-prev="%s" data-transcript-page-size="%d" hidden></div>`,
		html.EscapeString(strconv.Itoa(page.Cursor)),
		html.EscapeString(strconv.Itoa(page.Offset)),
		more,
		prev,
		page.PageSize,
	)
}

// colorTranscriptCues marks each cue with the dominant stored speaker turn.
// A mapped display name is applied separately, and only when that identity is current.
func colorTranscriptCues(cues []components.TranscriptCue, turns []analysistimeline.Turn) []components.TranscriptCue {
	if len(cues) == 0 || len(turns) == 0 {
		return cues
	}
	timelineCues := make([]analysistimeline.Cue, len(cues))
	for i, cue := range cues {
		timelineCues[i] = analysistimeline.Cue{ID: i, Start: cue.Start, End: cue.End, Text: cue.Text}
	}
	attributed := analysistimeline.AttributeSpeakers(timelineCues, turns)
	out := append([]components.TranscriptCue(nil), cues...)
	for i, cue := range attributed {
		label := strings.TrimSpace(cue.Speaker)
		if label == "" {
			continue
		}
		out[i].SpeakerLabel = label
		out[i].SpeakerColor = components.SpeakerSwatch(label)
	}
	return out
}

func loadTranscriptCues(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]components.TranscriptCue, error) {
	if dbc == nil {
		return nil, errors.New("database unavailable")
	}
	videoKey := videoID.String()
	transcript, transcriptErr := dbc.Queries(ctx).GetVideoTranscript(ctx, videoID)
	return transcriptCues(transcript, transcriptErr, func() []components.TranscriptCue {
		if dir, err := fileserver.GetVideoDirForID(ctx, videoKey); err == nil {
			if vttPath := findVTTFile(dir, videoKey); vttPath != "" && !captions.FileIsSilenceOnly(vttPath) {
				if data, err := os.ReadFile(vttPath); err == nil {
					return transcriptCuesFromVTT(data)
				}
			}
		} else if b := plugin.Blobs(); b != nil {
			if data, ok := findVTTBlob(ctx, b, videoKey); ok {
				return transcriptCuesFromVTT(data)
			}
		}
		return nil
	})
}

func transcriptCues(tr *db.VideoTranscript, transcriptErr error, readSidecar func() []components.TranscriptCue) ([]components.TranscriptCue, error) {
	if transcriptErr == nil {
		return transcriptCuesFromStoredRow(tr)
	}
	if !errors.Is(transcriptErr, pgx.ErrNoRows) {
		return nil, transcriptErr
	}
	return readSidecar(), nil
}

func transcriptCuesFromStoredRow(tr *db.VideoTranscript) ([]components.TranscriptCue, error) {
	if tr == nil {
		return nil, nil
	}
	stored, err := captions.CuesFromStoredTranscript(tr.Cues, tr.Raw)
	if err != nil {
		return nil, err
	}
	if captions.SilenceOnly(stored) {
		return nil, nil
	}
	cues := make([]components.TranscriptCue, 0, len(stored))
	for _, cue := range stored {
		cues = append(cues, components.TranscriptCue{Start: cue.Start, End: cue.End, Text: cue.Text})
	}
	return cues, nil
}

func transcriptCuesFromVTT(data []byte) []components.TranscriptCue {
	doc, err := captions.ParseString(string(data))
	if err != nil {
		return nil
	}
	lines := captions.ReadableLines(doc.Cues)
	cues := make([]components.TranscriptCue, 0, len(lines))
	for _, cue := range lines {
		cues = append(cues, components.TranscriptCue{Start: cue.Start, End: cue.End, Text: cue.Text})
	}
	return cues
}

// findVTTFile locates a VTT caption file for the given video, mirroring the
// captions handler logic (prefer English → und → any).
func findVTTFile(dir, videoID string) string {
	candidates := []string{
		filepath.Join(dir, videoID+".captions.en.vtt"),
		filepath.Join(dir, videoID+".captions.und.vtt"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	glob := filepath.Join(dir, videoID+".captions.*.vtt")
	matches, _ := filepath.Glob(glob)
	for _, p := range matches {
		if strings.HasSuffix(strings.ToLower(p), ".src.vtt") {
			continue
		}
		return p
	}
	return ""
}

func findVTTBlob(ctx context.Context, b plugin.Blob, videoID string) ([]byte, bool) {
	for _, name := range []string{videoID + ".captions.en.vtt", videoID + ".captions.und.vtt"} {
		if data, err := readBlobKey(ctx, b, plugin.VideoKey(videoID, name)); err == nil {
			return data, true
		}
	}
	names, err := b.List(ctx, videoID+"/")
	if err != nil {
		return nil, false
	}
	prefix := strings.ToLower(videoID) + ".captions."
	for _, key := range names {
		base := strings.ToLower(filepath.Base(key))
		if !strings.HasPrefix(base, prefix) || !strings.HasSuffix(base, ".vtt") || strings.HasSuffix(base, ".src.vtt") {
			continue
		}
		if data, err := readBlobKey(ctx, b, key); err == nil {
			return data, true
		}
	}
	return nil, false
}

func readBlobKey(ctx context.Context, b plugin.Blob, key string) ([]byte, error) {
	r, _, err := b.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}
