package templates

import (
	"encoding/json"
	"strings"
)

// SceneChannelOption is one channel in the Scenes dropdown.
type SceneChannelOption struct {
	ID    string
	Label string
}

// SceneChannelOptions reads channel ids out of a filter. A filter shaped
// like {"channel":{"$in":["id"]}} must not turn the operator "$in" into a
// label. Names are display labels keyed by channel id.
func SceneChannelOptions(filter any, names map[string]string) []SceneChannelOption {
	ids := channelIDsFromFilter(filter)
	out := make([]SceneChannelOption, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || strings.HasPrefix(id, "$") || seen[id] {
			continue
		}
		seen[id] = true
		label := id
		if names != nil {
			if name := strings.TrimSpace(names[id]); name != "" {
				label = name
			}
		}
		label = visionOptionLabel(label)
		if label == "" {
			continue
		}
		out = append(out, SceneChannelOption{ID: id, Label: label})
	}
	return out
}

func channelIDsFromFilter(filter any) []string {
	switch v := filter.(type) {
	case nil:
		return nil
	case string:
		return []string{v}
	case []string:
		return append([]string(nil), v...)
	case []any:
		return stringsFromList(v)
	case map[string]any:
		return idsFromFilterMap(v)
	case json.RawMessage:
		var decoded any
		if json.Unmarshal(v, &decoded) != nil {
			return nil
		}
		return channelIDsFromFilter(decoded)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var decoded any
		if json.Unmarshal(raw, &decoded) != nil {
			return nil
		}
		if _, same := decoded.(map[string]any); !same && decoded == nil {
			return nil
		}
		if decodedMap, ok := decoded.(map[string]any); ok {
			return idsFromFilterMap(decodedMap)
		}
		return channelIDsFromFilter(decoded)
	}
}

func idsFromFilterMap(m map[string]any) []string {
	for _, key := range []string{"channel", "channel_id", "channels"} {
		val, ok := m[key]
		if !ok {
			continue
		}
		if ids, ok := stringsFromValue(val); ok {
			return ids
		}
		if text, ok := val.(string); ok {
			return []string{text}
		}
		nested, ok := val.(map[string]any)
		if !ok {
			continue
		}
		if ids, ok := stringsFromValue(nested["$in"]); ok {
			return ids
		}
		return idsFromFilterMap(nested)
	}
	if ids, ok := stringsFromValue(m["$in"]); ok {
		return ids
	}
	return nil
}

func stringsFromValue(v any) ([]string, bool) {
	switch list := v.(type) {
	case []string:
		return append([]string(nil), list...), true
	case []any:
		out := stringsFromList(list)
		if len(out) == 0 && len(list) > 0 {
			return nil, false
		}
		return out, true
	default:
		return nil, false
	}
}

func stringsFromList(list []any) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		text, ok := item.(string)
		if !ok {
			continue
		}
		out = append(out, text)
	}
	return out
}
