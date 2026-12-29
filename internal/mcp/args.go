package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unsafe"

	"github.com/google/jsonschema-go/jsonschema"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/editorial"
)

// argAlias is one row of the shared MCP argument alias table.
// Video rows accept id and video_id in either direction on tools that take a video.
// An alias that is already a real property is left alone: font_size on
// set_thumbnail_text is its own field, not a rewrite onto size.
type argAlias struct {
	Alias     string
	Canonical string
	Video     bool
	Tools     map[string]bool
}

var argAliases = []argAlias{
	{Alias: "id", Canonical: "video_id", Video: true},
	{Alias: "video_id", Canonical: "id", Video: true},
	{Alias: "font_size", Canonical: "size", Tools: map[string]bool{"set_thumbnail_text": true}},
}

// idArgs describes its field as a resource UUID. These tools still take a video.
var videoIDByToolName = map[string]bool{
	"get_video":              true,
	"get_related":            true,
	"refresh_video_metadata": true,
	"resolve_uri":            true,
	"list_clips":             true,
	"list_markers":           true,
	"get_transcript":         true,
}

type aliasRule struct {
	Alias     string
	Canonical string
}

// installArgAliases publishes alias keys and rewrites them before validation.
// The resolved validator is captured at AddTool time, so an alias has to be
// copied onto the canonical key before the handler runs.
func installArgAliases(srv *mcpsdk.Server) {
	rules := map[string][]aliasRule{}
	seen := 0
	forEachServerTool(srv, func(tool *mcpsdk.Tool, _ *mcpsdk.ToolHandler) {
		seen++
		if tool == nil {
			return
		}
		schema, _ := tool.InputSchema.(*jsonschema.Schema)
		var toolRules []aliasRule
		if canonical, alias, ok := videoArgBinding(schema, tool.Name); ok && tableHasAlias(alias, canonical, true) {
			toolRules = append(toolRules, aliasRule{Alias: alias, Canonical: canonical})
			documentAlias(schema, alias, canonical)
		}
		for _, spec := range argAliases {
			if spec.Video || schema == nil || schema.Properties == nil {
				continue
			}
			if spec.Tools != nil && !spec.Tools[tool.Name] {
				continue
			}
			if _, exists := schema.Properties[spec.Alias]; exists {
				continue
			}
			if _, ok := schema.Properties[spec.Canonical]; !ok {
				continue
			}
			toolRules = append(toolRules, aliasRule{Alias: spec.Alias, Canonical: spec.Canonical})
			documentAlias(schema, spec.Alias, spec.Canonical)
		}
		if len(toolRules) > 0 {
			rules[tool.Name] = toolRules
		}
	})
	if seen == 0 {
		panic("mcp arg aliases: no tools visible")
	}
	srv.AddReceivingMiddleware(argAliasMiddleware(rules))
}

func tableHasAlias(alias, canonical string, video bool) bool {
	for _, spec := range argAliases {
		if spec.Video == video && spec.Alias == alias && spec.Canonical == canonical {
			return true
		}
	}
	return false
}

// videoArgBinding reports the canonical video argument and the alias to publish.
// Tools that already have both id and video_id keep those fields distinct.
func videoArgBinding(schema *jsonschema.Schema, toolName string) (canonical, alias string, ok bool) {
	// Workflow v1 operations have multiple kinds of identifiers. The shared
	// HTTP and MCP schema uses explicit video_id, project_id and job_id.
	if _, versioned := editorial.Catalog[toolName]; versioned {
		return "", "", false
	}
	if schema == nil || schema.Properties == nil {
		return "", "", false
	}
	idProp := schema.Properties["id"]
	videoProp := schema.Properties["video_id"]
	hasID := idProp != nil && !documentedAlias(idProp)
	hasVideo := videoProp != nil && !documentedAlias(videoProp)
	if hasID && hasVideo {
		return "", "", false
	}
	if hasVideo && !hasID {
		return "video_id", "id", true
	}
	if hasID && !hasVideo && videoIDProperty(toolName, idProp) {
		return "id", "video_id", true
	}
	return "", "", false
}

func documentedAlias(prop *jsonschema.Schema) bool {
	return prop != nil && strings.HasPrefix(prop.Description, "Alias of ")
}

func toolInputSchema(tool *mcpsdk.Tool) *jsonschema.Schema {
	if tool == nil {
		return nil
	}
	schema, _ := tool.InputSchema.(*jsonschema.Schema)
	return schema
}

func videoIDProperty(toolName string, prop *jsonschema.Schema) bool {
	if videoIDByToolName[toolName] {
		return true
	}
	if prop == nil {
		return false
	}
	desc := strings.ToLower(prop.Description)
	if !strings.Contains(desc, "video") {
		return false
	}
	for _, skip := range []string{"channel", "person", "creator", "webhook", "project"} {
		if strings.Contains(desc, skip) {
			return false
		}
	}
	return true
}

func documentAlias(schema *jsonschema.Schema, alias, canonical string) {
	if schema.Properties == nil {
		schema.Properties = map[string]*jsonschema.Schema{}
	}
	if _, exists := schema.Properties[alias]; exists {
		return
	}
	documented := &jsonschema.Schema{
		Type:        "string",
		Description: "Alias of " + canonical + ". Same video UUID. If both are set and differ, the call is rejected.",
	}
	if src := schema.Properties[canonical]; src != nil && src.Type != "" {
		documented.Type = src.Type
	}
	schema.Properties[alias] = documented
	for _, name := range schema.PropertyOrder {
		if name == alias {
			return
		}
	}
	schema.PropertyOrder = append(schema.PropertyOrder, alias)
}

func argAliasMiddleware(rules map[string][]aliasRule) mcpsdk.Middleware {
	return func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			if method == "tools/call" {
				call, ok := req.(*mcpsdk.CallToolRequest)
				if ok && call != nil && call.Params != nil {
					if toolRules := rules[call.Params.Name]; len(toolRules) > 0 {
						rewritten, err := applyArgAliases(call.Params.Arguments, toolRules)
						if err != nil {
							var res mcpsdk.CallToolResult
							res.SetError(err)
							return &res, nil
						}
						call.Params.Arguments = rewritten
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}

func applyArgAliases(raw json.RawMessage, rules []aliasRule) (json.RawMessage, error) {
	if len(rules) == 0 || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return raw, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw, nil
	}
	for _, rule := range rules {
		aliasRaw, hasAlias := obj[rule.Alias]
		if !hasAlias {
			continue
		}
		canonRaw, hasCanon := obj[rule.Canonical]
		switch {
		case rawBlank(aliasRaw):
			delete(obj, rule.Alias)
		case !hasCanon || rawBlank(canonRaw):
			obj[rule.Canonical] = aliasRaw
			delete(obj, rule.Alias)
		case rawSame(aliasRaw, canonRaw):
			delete(obj, rule.Alias)
		default:
			return nil, aliasConflict(rule)
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func aliasConflict(rule aliasRule) error {
	if (rule.Alias == "id" && rule.Canonical == "video_id") || (rule.Alias == "video_id" && rule.Canonical == "id") {
		return errors.New("id and video_id differ")
	}
	return fmt.Errorf("%s and %s differ", rule.Alias, rule.Canonical)
}

func rawBlank(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil && strings.TrimSpace(text) == "" {
		return true
	}
	return false
}

func rawSame(a, b json.RawMessage) bool {
	var left, right string
	if json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil {
		return strings.TrimSpace(left) == strings.TrimSpace(right)
	}
	return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
}

// forEachServerTool visits tools stored on the server. Map values are not
// addressable, so the tool pointer is recovered with reflect.Value.Pointer.
func forEachServerTool(srv *mcpsdk.Server, fn func(*mcpsdk.Tool, *mcpsdk.ToolHandler)) {
	if srv == nil {
		return
	}
	toolsField := reflect.ValueOf(srv).Elem().FieldByName("tools")
	if !toolsField.IsValid() || toolsField.Kind() != reflect.Pointer || toolsField.IsNil() {
		return
	}
	features := toolsField.Elem().FieldByName("features")
	if features.Kind() != reflect.Map {
		return
	}
	iter := features.MapRange()
	for iter.Next() {
		val := iter.Value()
		if val.Kind() != reflect.Pointer || val.IsNil() {
			continue
		}
		slot := reflect.NewAt(val.Type().Elem(), unsafe.Pointer(val.Pointer())).Elem()
		toolField := slot.FieldByName("tool")
		if toolField.Kind() != reflect.Pointer || toolField.IsNil() {
			continue
		}
		tool := (*mcpsdk.Tool)(unsafe.Pointer(toolField.Pointer()))
		handlerField := slot.FieldByName("handler")
		var handler *mcpsdk.ToolHandler
		if handlerField.IsValid() {
			handler = (*mcpsdk.ToolHandler)(unsafe.Pointer(handlerField.UnsafeAddr()))
		}
		fn(tool, handler)
	}
}
