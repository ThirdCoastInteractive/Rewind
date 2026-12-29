package mcp

import (
	"encoding/json"
	"fmt"
	"math"

	"thirdcoast.systems/rewind/internal/transcription"
)

// parseRepairArg accepts a JSON number of seconds or a clock string.
func parseRepairArg(v any) (float64, error) {
	switch n := v.(type) {
	case string:
		return transcription.ParseRepairTime(n)
	case float64:
		return finiteSeconds(n)
	case float32:
		return finiteSeconds(float64(n))
	case int:
		return finiteSeconds(float64(n))
	case int32:
		return finiteSeconds(float64(n))
	case int64:
		return finiteSeconds(float64(n))
	case uint:
		return finiteSeconds(float64(n))
	case uint32:
		return finiteSeconds(float64(n))
	case uint64:
		return finiteSeconds(float64(n))
	case json.Number:
		return transcription.ParseRepairTime(n.String())
	default:
		return 0, fmt.Errorf("invalid time")
	}
}

func finiteSeconds(n float64) (float64, error) {
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0, fmt.Errorf("invalid time")
	}
	return n, nil
}
