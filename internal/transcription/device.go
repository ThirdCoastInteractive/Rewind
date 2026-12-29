package transcription

import "strings"

// CPUPromptVersion identifies legacy ingest/catchup rows. These rows only use
// CPU when the current ingest device setting explicitly requests it.
const CPUPromptVersion = "asr-cpu"

// EffectiveDevice resolves the device used for one transcription job. Legacy
// asr-cpu jobs inherit the current Whisper device unless ingest explicitly
// requests CPU, preserving compatibility with already queued rows.
func EffectiveDevice(promptVersion, whisperDevice, ingestDevice string) string {
	device := strings.TrimSpace(whisperDevice)
	if strings.EqualFold(strings.TrimSpace(promptVersion), CPUPromptVersion) {
		if ingest := strings.TrimSpace(ingestDevice); ingest != "" {
			device = ingest
		}
	}
	return strings.ToLower(device)
}

// ReplacePromptVersion is the Captions button. A finished transcript is left
// alone unless the job carries this version.
const ReplacePromptVersion = "asr-replace"
