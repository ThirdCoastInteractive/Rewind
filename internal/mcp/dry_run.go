package mcp

import (
	"errors"

	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	wouldEnqueue = "would_enqueue"
	wouldTag     = "would_tag"
	wouldRelease = "would_release"
	wouldRedo    = "would_redo"
	wouldMerge   = "would_merge"
)

func dryRunBody(status string, fields map[string]any) map[string]any {
	out := map[string]any{"dry_run": true, "status": status}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

// requireMLPlugin matches plugin.Enqueue (and Requeue when requeue is set)
// without inserting a job.
func requireMLPlugin(requeue bool) error {
	m := plugin.Jobs()
	if m == nil {
		return errors.New("ml plugin not registered")
	}
	if requeue {
		if _, ok := m.(plugin.MLRequeuer); !ok {
			return errors.New("ml plugin does not support explicit requeue")
		}
	}
	return nil
}
