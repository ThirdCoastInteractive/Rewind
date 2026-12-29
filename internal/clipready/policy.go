package clipready

import (
	"fmt"

	"thirdcoast.systems/rewind/pkg/plugin"
)

// Policy is how one creator wants a new file analyzed.
// CreatorID is unset when the video has no show and no channel creator.
type Policy struct {
	Playable          bool
	FaceDataAvailable bool
	Auto              bool
	Priority          int32
	Analyses          []string
	CreatorID         string
	ChannelID         string
	Title             string
	SourceURL         string
	DurationS         *int32
	Published         string
}

// DefaultPolicy queues transcript and speaker analysis for an unconfigured creator.
func DefaultPolicy() Policy {
	return Policy{
		Auto:     true,
		Priority: plugin.PriorityFresh,
		Analyses: []string{KindTranscribe, KindDiarize},
	}
}

// Wants reports whether this creator asked for kind.
func (p Policy) Wants(kind string) bool {
	for _, have := range p.Analyses {
		if have == kind {
			return true
		}
	}
	return false
}

// GatesFor turns the creator list and the live model switches into requirements.
func GatesFor(p Policy, audioOn, diarizeOn bool) Gates {
	return Gates{
		WantTranscript: true,
		// Audio-event output is optional evidence; it never blocks clipping.
		WantAudio:   false,
		WantDiarize: diarizeOn && p.Wants(KindDiarize),
	}
}

// ValidatePriority accepts the ML queue range. Lower numbers run first.
func ValidatePriority(priority int32) error {
	if priority < 1 || priority > 1000 {
		return fmt.Errorf("priority must be from 1 to 1000")
	}
	return nil
}
