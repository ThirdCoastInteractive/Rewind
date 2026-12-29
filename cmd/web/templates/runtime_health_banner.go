package templates

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/a-h/templ"
	"thirdcoast.systems/rewind/internal/db"
)

// RuntimeHealthBanner is the grouped down-runtime notice.
// It stays empty when every runtime is up.
//
// The jobs list already has the health rows. Include it as the first child
// of <div id="ml-jobs-list"> inside templ MLJobsList in jobs.templ:
//
//	@RuntimeHealthBanner(health, parkedCounts)
func RuntimeHealthBanner(rows []*db.MlRuntimeHealth, parkedCounts map[string]int64) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		byKind := make(map[string]*db.MlRuntimeHealth, len(rows))
		for _, row := range rows {
			if row != nil && row.Kind != "" {
				byKind[row.Kind] = row
			}
		}
		runtimes := []struct {
			name    string
			aliases []string
		}{
			{"textcls", []string{"textcls", "speech_tone", "comment_classify"}},
			{"ollama", []string{"ollama", "context_windows", "clip_judgment"}},
			{"vision", []string{"vision", "visual_index"}},
			{"diarize", []string{"diarize", "voice_match"}},
			{"audio_events", []string{"audio_events"}},
			{"whisper", []string{"whisper", "transcribe"}},
		}
		type downRuntime struct {
			name      string
			row       *db.MlRuntimeHealth
			lastError string
		}
		down := make([]downRuntime, 0, len(runtimes))
		for _, runtime := range runtimes {
			var row *db.MlRuntimeHealth
			for _, alias := range runtime.aliases {
				if byKind[alias] != nil {
					row = byKind[alias]
					break
				}
			}
			if row == nil {
				down = append(down, downRuntime{name: runtime.name, lastError: "runtime is down: health not reported"})
				continue
			}
			errText := row.LastError
			low := strings.ToLower(strings.TrimSpace(errText))
			if strings.Contains(low, "runtime is down") || strings.Contains(low, "health not reported") {
				down = append(down, downRuntime{name: runtime.name, row: row, lastError: errText})
			}
		}
		if len(down) == 0 {
			return nil
		}
		if _, err := io.WriteString(w, `<div id="runtime-health-banner" role="status" class="proc-runtime-banner"><p class="proc-runtime-banner-title">ML runtime down</p><ul>`); err != nil {
			return err
		}
		for _, rt := range down {
			if _, err := io.WriteString(w, "<li>"); err != nil {
				return err
			}
			if _, err := io.WriteString(w, templ.EscapeString(rt.name)+" is down"); err != nil {
				return err
			}
			if count := parkedCounts[rt.name]; count == 1 {
				if _, err := io.WriteString(w, " · 1 job parked"); err != nil {
					return err
				}
			} else {
				if _, err := io.WriteString(w, fmt.Sprintf(" · %d jobs parked", count)); err != nil {
					return err
				}
			}
			if rt.row != nil && rt.row.DownSince.Valid {
				if _, err := io.WriteString(w, " · down since "+rt.row.DownSince.Time.Local().Format("Jan 2 · 15:04")); err != nil {
					return err
				}
			} else {
				if _, err := io.WriteString(w, " · down since unknown"); err != nil {
					return err
				}
			}
			if rt.row != nil && rt.row.VerifiedAt.Valid {
				if _, err := io.WriteString(w, " · last healthy "+rt.row.VerifiedAt.Time.Local().Format("Jan 2 · 15:04")); err != nil {
					return err
				}
			} else {
				if _, err := io.WriteString(w, " · last healthy unknown"); err != nil {
					return err
				}
			}
			if rt.lastError != "" {
				if _, err := io.WriteString(w, ". "+templ.EscapeString(rt.lastError)); err != nil {
					return err
				}
			}
			if _, err := io.WriteString(w, "</li>"); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "</ul></div>")
		return err
	})
}
