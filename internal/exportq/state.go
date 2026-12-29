package exportq

import (
	"fmt"
	"strings"
)

// QueueGateView is the encoder pool used to explain a queued export.
type QueueGateView struct {
	Paused      bool
	Concurrency int
	Processing  int
}

// DecorateJob sets the queue label from the row and the encoder pool.
// censor-verified means the stored censor metadata passed. It does not mean
// the rendered file was decoded.
func DecorateJob(job Job, gate QueueGateView) Job {
	// A retry keeps the same ID; only a finished attempt has current evidence.
	if job.Status == "queued" || job.Status == "processing" {
		job.CensorResult = nil
	}
	switch job.Status {
	case "queued":
		job.State = "queued"
		if exportJob(job) && gate.Paused {
			job.State = "blocked"
			job.WaitReason = "export queue is paused"
		} else if exportJob(job) && job.Position == 1 && gate.Concurrency > 0 && gate.Processing >= gate.Concurrency {
			job.WaitReason = fmt.Sprintf("encoder slots are full (%d/%d)", gate.Processing, gate.Concurrency)
		}
	case "processing":
		job.State = "processing"
	case "ready":
		job.State = "rendered"
		if job.CensorResult != nil && strings.EqualFold(strings.TrimSpace(job.CensorResult.Status), "ok") {
			job.State = "censor-verified"
		}
	default:
		if job.Status != "" {
			job.State = job.Status
		}
	}
	return job
}

func exportJob(job Job) bool {
	return job.Kind == "" || job.Kind == "export"
}
