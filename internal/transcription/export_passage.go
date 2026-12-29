package transcription

import (
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const exportPassagePrefix = "export-passage-v1:"

func IsExportPassageRepair(job *db.MlJob) bool {
	return job != nil && job.Kind == plugin.KindTranscribe && job.RepairTranscript && strings.HasPrefix(job.PromptVersion, exportPassagePrefix)
}

func MarkExportPassageRepair(plan *db.EnqueueGenerationRetryParams) {
	if plan != nil && !strings.HasPrefix(plan.PromptVersion, exportPassagePrefix) {
		plan.PromptVersion = exportPassagePrefix + plan.PromptVersion
	}
}

// Include nearby disputes in one recognition pass, bounded to 90 seconds of
// one recording. Recheck the whole export before considering another passage.
func ExportPassage(words []censor.TimingTarget, duration float64) (RepairRange, bool) {
	if len(words) == 0 || duration <= 0 {
		return RepairRange{}, false
	}
	first := words[0]
	if first.SourceTime < 0 || first.SourceTime >= duration || math.IsNaN(first.SourceTime) {
		return RepairRange{}, false
	}
	start := max(0, math.Floor(first.SourceTime)-20)
	end := min(duration, math.Ceil(first.SourceTime)+20)
	for _, w := range words[1:] {
		if w.VideoID == first.VideoID && w.SourceTime >= first.SourceTime && w.SourceTime < duration && w.SourceTime <= first.SourceTime+49 {
			end = max(end, min(duration, math.Ceil(w.SourceTime)+20))
		}
	}
	return RepairRange{Start: start, End: end}, true
}
