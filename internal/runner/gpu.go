package runner

const (
	WhisperMB  = 2048
	NemotronMB = 2048
	// ContextMB is the resident budget for the 4B context model, weights plus a working prompt.
	ContextMB = 5120
)

// Decision is what is already loaded and what work is ready.
// FreeMB is memory still available; loaded models are already subtracted by the caller.
type Decision struct {
	FreeMB           int
	WhisperLoaded    bool
	NemotronLoaded   bool
	ContextLoaded    bool
	SpeakerWavReady  bool
	TranscriptDone   bool
	ContextBatchLeft bool
}

// Loads is which weights to bring in. Waiting is a memory stall, not a missing file.
// There is no unload flag: a loaded model stays loaded.
type Loads struct {
	LoadWhisper  bool
	LoadNemotron bool
	LoadContext  bool
	WaitNemotron bool
	WaitContext  bool
}

// Decide chooses loads in whisper, nemotron, context order, subtracting each load from the free memory left.
func Decide(in Decision) Loads {
	free := in.FreeMB
	var out Loads
	if !in.WhisperLoaded && free >= WhisperMB {
		out.LoadWhisper = true
		free -= WhisperMB
	}
	if in.SpeakerWavReady && !in.NemotronLoaded {
		if free >= NemotronMB {
			out.LoadNemotron = true
			free -= NemotronMB
		} else {
			out.WaitNemotron = true
		}
	}
	if in.TranscriptDone && in.ContextBatchLeft && !in.ContextLoaded {
		if free >= ContextMB {
			out.LoadContext = true
		} else {
			out.WaitContext = true
		}
	}
	return out
}

// Work is one video's runnable passes.
type Work struct {
	MissingSpan      bool
	SpeakerWavReady  bool
	NemotronIdle     bool
	TranscriptDone   bool
	ContextBatchLeft bool
	ShortLeft        bool
}

// Step returns the next pass for one video: whisper, then nemotron, then context.
// Nemotron does not wait for the transcript. Short scoring is a context pass.
func Step(in Work) string {
	if in.MissingSpan {
		return "whisper"
	}
	if in.SpeakerWavReady && in.NemotronIdle {
		return "nemotron"
	}
	if in.TranscriptDone && (in.ContextBatchLeft || in.ShortLeft) {
		return "context"
	}
	return ""
}
