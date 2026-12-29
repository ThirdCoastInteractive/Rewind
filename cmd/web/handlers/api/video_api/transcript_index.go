package video_api

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// transcriptIndexCue is one caption line for the watch transcript.
// The list is the whole video. The browser paints only the rows in view.
type transcriptIndexCue struct {
	Concurrent []concurrentLine `json:"concurrent_speech,omitempty"`
	Start      float64          `json:"start"`
	End        float64          `json:"end"`
	Text       string           `json:"text"`
	Speaker    string           `json:"speaker,omitempty"`
	// Key is the diarization label, even when Speaker is a display name.
	Key   string `json:"key,omitempty"`
	Color string `json:"color,omitempty"`
	Also  string `json:"also,omitempty"`
}

type concurrentLine struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type transcriptIndexPayload struct {
	ReplaceFrom float64              `json:"replace_from,omitempty"`
	Cues        []transcriptIndexCue `json:"cues"`
	Notice      string               `json:"notice,omitempty"`
}

// HandleTranscriptIndex returns every caption cue for one video.
// Search and scroll run on this list. The response is not a playhead window.
func HandleTranscriptIndex(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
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
		var cues []components.TranscriptCue
		var replaceFrom float64
		if start, parseErr := strconv.ParseFloat(c.QueryParam("since"), 64); parseErr == nil &&
			video.IngestOpen && video.PlayableThrough != nil && start > 0 && start < *video.PlayableThrough && !math.IsInf(start, 0) {
			// Include a preceding cue for line wrapping across the replacement boundary.
			raw, readErr := dbc.Queries(ctx).GetLiveTranscriptTail(ctx, &db.GetLiveTranscriptTailParams{VideoID: videoUUID, SinceS: math.Max(0, start-15)})
			if readErr != nil {
				return echo.NewHTTPError(500, "could not load recent captions")
			}
			replaceFrom = start
			if len(raw) > 2 {
				cues, err = transcriptCuesFromStoredRow(&db.VideoTranscript{Cues: raw})
				for len(cues) > 0 && cues[0].Start < start {
					cues = cues[1:]
				}
			}
		} else {
			cues, err = loadTranscriptCues(ctx, dbc, videoUUID)
		}
		if err != nil {
			return echo.NewHTTPError(500, "could not load transcript")
		}
		state, verified, status, message := verifiedTranscriptIdentity(ctx, dbc, video, "")
		var colors map[string]string
		if verified {
			colors = speakerStateColors(ctx, dbc, state)
		}
		rows := buildTranscriptIndex(cues, state, verified, status, colors)
		notice := ""
		if status != "" && status != "succeeded" {
			notice = message
		}
		c.Response().Header().Set("Cache-Control", "private, no-store")
		return c.JSON(200, transcriptIndexPayload{Cues: rows, Notice: notice, ReplaceFrom: replaceFrom})
	}
}

// buildTranscriptIndex copies every cue into a compact row.
// A long video stays in this slice. Callers must not clip it to a page.
func buildTranscriptIndex(cues []components.TranscriptCue, state speakeridentity.State, verified bool, speakerStatus string, colors map[string]string) []transcriptIndexCue {
	copied := append([]components.TranscriptCue(nil), cues...)
	assigned := assignPrimarySpeakers(copied, state.Turns)
	decorated := decorateTranscriptPage(transcriptPage{Cues: assigned, Turns: state.Turns}, state, verified, speakerStatus, colors)
	rows := make([]transcriptIndexCue, 0, len(decorated))
	index := analysistimeline.NewSpeakerIndex(state.Turns)
	unidentified := analysistimeline.NewSpeakerIndex(state.Anonymous)
	for _, cue := range decorated {
		var lines []concurrentLine
		key := strings.TrimSpace(cue.PrimarySpeaker)
		if strings.HasPrefix(key, "voice_") {
			key = ""
		}
		if verified && speakerStatus == "succeeded" {
			for _, span := range unidentified.Concurrent(cue.Start, cue.End) {
				_, suffix, ok := strings.Cut(span.Speaker, "_stream_")
				if ok {
					lines = append(lines, concurrentLine{Name: "Unidentified voice " + suffix, Text: span.Text})
				}
			}
			for _, span := range index.Concurrent(cue.Start, cue.End) {
				if id, ok := state.Identities[span.Speaker]; ok && id.DisplayName != "" {
					lines = append(lines, concurrentLine{Name: id.DisplayName, Text: span.Text})
				}
			}
		}
		rows = append(rows, transcriptIndexCue{
			Concurrent: lines,
			Start:      cue.Start,
			End:        cue.End,
			Text:       cue.Text,
			Speaker:    transcriptIndexSpeaker(cue),
			Key:        key,
			Color:      transcriptIndexColor(cue),
			Also:       components.TranscriptAlsoSpeakingLabel(cue),
		})
	}
	if rows == nil {
		rows = []transcriptIndexCue{}
	}
	return rows
}

func transcriptIndexSpeaker(cue components.TranscriptCue) string {
	if name := components.TranscriptPrimaryName(cue); name != "" {
		return name
	}
	return strings.TrimSpace(cue.SpeakerLabel)
}

func transcriptIndexColor(cue components.TranscriptCue) string {
	if color := components.SafeSpeakerColor(cue.SpeakerColor); color != "" {
		return color
	}
	if name := strings.TrimSpace(cue.PrimarySpeaker); name != "" {
		return components.SpeakerSwatch(name)
	}
	if label := strings.TrimSpace(cue.SpeakerLabel); label != "" {
		return components.SpeakerSwatch(label)
	}
	return ""
}

// transcriptIndexRevElement asks the open transcript to reload after a speaker edit.
// The cue list itself stays under the scroll view and is not replaced.
func transcriptIndexRevElement() string {
	return fmt.Sprintf(`<div id="transcript-index-rev" data-transcript-rev="%d" hidden></div>`, time.Now().UnixNano())
}
