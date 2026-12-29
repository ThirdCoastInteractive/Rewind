package filters

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

const (
	maxFilterStack = 64
	maxFilterJSON  = 8192
)

var (
	filterTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
	filterKeyPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,40}$`)
)

// Op is one edit to apply to the filter stack the browser last received.
type Op struct {
	Name   string
	Type   string
	Index  *int
	Dir    int
	Key    string
	Value  json.RawMessage
	Params json.RawMessage
}

// Apply returns the stack after one add, remove, move, set, or preset.
// An empty name returns a copy of the stack.
func Apply(stack []FilterStackEntry, op Op) ([]FilterStackEntry, error) {
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return cloneStack(stack), nil
	}
	if len(op.Params) > maxFilterJSON || len(op.Value) > maxFilterJSON {
		return nil, fmt.Errorf("filter value is too large")
	}
	switch name {
	case "add":
		return applyAdd(stack, op)
	case "remove":
		return applyRemove(stack, op)
	case "move":
		return applyMove(stack, op)
	case "set":
		return applySet(stack, op)
	case "preset":
		return applyPreset(stack, op)
	default:
		return nil, fmt.Errorf("unknown filter op")
	}
}

func applyAdd(stack []FilterStackEntry, op Op) ([]FilterStackEntry, error) {
	if len(stack) >= maxFilterStack {
		return nil, fmt.Errorf("filter stack is full")
	}
	filterType := strings.TrimSpace(op.Type)
	if !filterTypePattern.MatchString(filterType) {
		return nil, fmt.Errorf("filter type is invalid")
	}
	params, err := decodeParams(op.Params)
	if err != nil {
		return nil, err
	}
	next := cloneStack(stack)
	return append(next, FilterStackEntry{Type: filterType, Params: params}), nil
}

func applyRemove(stack []FilterStackEntry, op Op) ([]FilterStackEntry, error) {
	index, err := filterIndex(op.Index, len(stack))
	if err != nil {
		return nil, err
	}
	next := cloneStack(stack)
	return append(next[:index], next[index+1:]...), nil
}

func applyMove(stack []FilterStackEntry, op Op) ([]FilterStackEntry, error) {
	if op.Dir != -1 && op.Dir != 1 {
		return nil, fmt.Errorf("filter move direction is invalid")
	}
	index, err := filterIndex(op.Index, len(stack))
	if err != nil {
		return nil, err
	}
	dest := index + op.Dir
	if dest < 0 || dest >= len(stack) {
		return nil, fmt.Errorf("filter move is out of range")
	}
	next := cloneStack(stack)
	next[index], next[dest] = next[dest], next[index]
	return next, nil
}

func applySet(stack []FilterStackEntry, op Op) ([]FilterStackEntry, error) {
	index, err := filterIndex(op.Index, len(stack))
	if err != nil {
		return nil, err
	}
	if !filterKeyPattern.MatchString(op.Key) {
		return nil, fmt.Errorf("filter param is invalid")
	}
	value, err := decodeValue(op.Value)
	if err != nil {
		return nil, err
	}
	next := cloneStack(stack)
	if next[index].Params == nil {
		next[index].Params = map[string]any{}
	}
	next[index].Params[op.Key] = value
	return next, nil
}

func applyPreset(stack []FilterStackEntry, op Op) ([]FilterStackEntry, error) {
	index, err := filterIndex(op.Index, len(stack))
	if err != nil {
		return nil, err
	}
	params, err := decodeParams(op.Params)
	if err != nil {
		return nil, err
	}
	if params == nil {
		return nil, fmt.Errorf("filter preset is empty")
	}
	next := cloneStack(stack)
	next[index].Params = params
	return next, nil
}

func filterIndex(index *int, n int) (int, error) {
	if index == nil || *index < 0 || *index >= n {
		return 0, fmt.Errorf("filter index is out of range")
	}
	return *index, nil
}

func decodeParams(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("filter params are invalid")
	}
	if params == nil {
		return map[string]any{}, nil
	}
	return params, nil
}

func decodeValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("filter value is required")
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("filter value is invalid")
	}
	return value, nil
}

func cloneStack(stack []FilterStackEntry) []FilterStackEntry {
	if len(stack) == 0 {
		return []FilterStackEntry{}
	}
	out := make([]FilterStackEntry, len(stack))
	for i, entry := range stack {
		out[i] = FilterStackEntry{Type: entry.Type, Params: cloneParams(entry.Params)}
	}
	return out
}

func cloneParams(params map[string]any) map[string]any {
	if len(params) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(params))
	for key, value := range params {
		out[key] = value
	}
	return out
}
