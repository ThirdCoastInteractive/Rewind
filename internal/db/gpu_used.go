package db

import (
	"context"
	"encoding/json"
)

// SetGPUUsedMB records the card's used memory, in MB, for the jobs page.
func (q *Queries) SetGPUUsedMB(ctx context.Context, mb int) error {
	if q == nil || mb < 0 {
		return nil
	}
	return q.SetGPUUsed(ctx, int32(mb))
}

// GPUUsedMB reads the last used-memory reading, in MB.
func (q *Queries) GPUUsedMB(ctx context.Context) (int, bool) {
	if q == nil {
		return 0, false
	}
	raw, err := q.GetGPUUsed(ctx)
	if err != nil {
		return 0, false
	}
	var mb int
	if err := json.Unmarshal(raw, &mb); err != nil || mb < 0 {
		return 0, false
	}
	return mb, true
}
