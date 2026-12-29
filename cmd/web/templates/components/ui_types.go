package components

import (
	"strings"
	"unicode"

	"github.com/a-h/templ"
)

// uiStatusTone limits status classes to the supported monochrome palette.
func uiStatusTone(tone string) string {
	switch tone {
	case "positive", "warning", "negative", "active":
		return tone
	default:
		return "neutral"
	}
}

func uiProgressMax(max int) int {
	if max < 1 {
		return 100
	}
	return max
}

func uiClampProgress(value, max int) int {
	max = uiProgressMax(max)
	if value < 0 {
		return 0
	}
	if value > max {
		return max
	}
	return value
}

func uiProgressPercent(value, max int) int {
	max = uiProgressMax(max)
	return uiClampProgress(value, max) * 100 / max
}

func uiTreeLevel(level int) int {
	if level < 1 {
		return 1
	}
	return level
}

func fontSelectOptions(fonts []string) []SelectOption {
	options := make([]SelectOption, 0, len(fonts))
	for _, font := range fonts {
		options = append(options, SelectOption{Value: font, Label: font})
	}
	return options
}

func selectOptionContains(options []SelectOption, selected string) bool {
	for _, option := range options {
		if option.Value == selected {
			return true
		}
	}
	return false
}

func uiTabIndex(selected bool) string {
	// Every tab remains keyboard reachable until callers wire a complete roving-tabindex controller.
	return "0"
}

func uiTreeSelectedClass(selected bool) string {
	if selected {
		return " ui-tree-row-selected"
	}
	return ""
}

// ButtonOptions describes the visual and pending state for a shared button.
type ButtonOptions struct {
	Variant       string
	Size          string
	Icon          string
	FullWidth     bool
	Class         string
	Disabled      bool
	PendingSignal string
	PendingLabel  string
}

// FormOptions identifies the DataStar request indicator owned by a shared form.
type FormOptions struct {
	PendingSignal string
}

// TabOptions describes one tab and its controlled panel.
type TabOptions struct {
	ID       string
	Controls string
	Selected bool
}

// FieldOptions supplies the accessible label and supporting text for a field wrapper.
type FieldOptions struct {
	ID       string
	Label    string
	Help     string
	Error    string
	Value    string
	Required bool
}

func (opts FieldOptions) controlID(name string) string {
	if strings.TrimSpace(opts.ID) != "" {
		return strings.TrimSpace(opts.ID)
	}
	return name
}

func withFieldID(opts FieldOptions, name string, attrs templ.Attributes) FieldOptions {
	opts.ID = opts.controlID(name)
	if explicitID := toString(attrs["id"]); strings.TrimSpace(explicitID) != "" {
		opts.ID = strings.TrimSpace(explicitID)
	}
	return opts
}

// ControlAttrs adds the ID, validation state, and descriptive text relationship for a field control.
func (opts FieldOptions) ControlAttrs(name, className string, attrs templ.Attributes) templ.Attributes {
	result := templ.Attributes{}
	for key, value := range attrs {
		result[key] = value
	}
	id := opts.controlID(name)
	if explicitID := toString(result["id"]); strings.TrimSpace(explicitID) != "" {
		id = strings.TrimSpace(explicitID)
	}
	if _, ok := result["id"]; !ok {
		result["id"] = id
	}
	if _, ok := result["name"]; !ok {
		result["name"] = name
	}
	if previous, ok := result["class"]; ok && strings.TrimSpace(toString(previous)) != "" {
		className = strings.TrimSpace(toString(previous)) + " " + className
	}
	if className != "" {
		result["class"] = className
	}
	if opts.Required {
		result["required"] = true
	}
	if opts.Error != "" {
		result["aria-invalid"] = "true"
	}
	descriptionID := ""
	if opts.Error != "" {
		descriptionID = id + "-error"
	} else if opts.Help != "" {
		descriptionID = id + "-help"
	}
	if descriptionID != "" {
		if previous, ok := result["aria-describedby"]; ok && strings.TrimSpace(toString(previous)) != "" {
			descriptionID = strings.TrimSpace(toString(previous)) + " " + descriptionID
		}
		result["aria-describedby"] = descriptionID
	}
	return result
}

func fieldInputAttrs(opts FieldOptions, name string, attrs templ.Attributes) templ.Attributes {
	result := templ.Attributes{}
	for key, value := range attrs {
		result[key] = value
	}
	if _, exists := result["value"]; !exists {
		result["value"] = opts.Value
	}
	return opts.ControlAttrs(name, "ui-control", result)
}

func toString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func uiAttrsWithClass(attrs templ.Attributes, className string) templ.Attributes {
	result := templ.Attributes{}
	for key, value := range attrs {
		result[key] = value
	}
	if previous := strings.TrimSpace(toString(result["class"])); previous != "" {
		className += " " + previous
	}
	if className != "" {
		result["class"] = className
	}
	return result
}

func disabledLinkAttributes(attrs templ.Attributes) templ.Attributes {
	result := templ.Attributes{}
	for key, value := range attrs {
		if key == "href" || key == "tabindex" || strings.HasPrefix(key, "data-on:click") {
			continue
		}
		result[key] = value
	}
	result["aria-disabled"] = "true"
	result["tabindex"] = "-1"
	return result
}

func dataStarIndicatorAttribute(signal string) string {
	var result strings.Builder
	for _, char := range signal {
		if unicode.IsUpper(char) {
			result.WriteByte('-')
			result.WriteRune(unicode.ToLower(char))
			continue
		}
		result.WriteRune(char)
	}
	return "data-indicator:" + result.String()
}

func buttonAttributes(opts ButtonOptions, attrs templ.Attributes, ownsIndicator bool) templ.Attributes {
	result := uiAttrsWithClass(attrs, configuredButtonClasses(opts))
	if opts.PendingSignal != "" {
		if ownsIndicator {
			result[dataStarIndicatorAttribute(opts.PendingSignal)] = ""
		}
		disabled := "$" + opts.PendingSignal
		if previous := toString(result["data-attr:disabled"]); previous != "" {
			disabled = "(" + previous + ") || " + disabled
		}
		if opts.Disabled {
			disabled += " || true"
		}
		if staticDisabled, ok := result["disabled"]; ok && truthyAttr(staticDisabled) {
			disabled += " || true"
		}
		result["data-attr:disabled"] = disabled
		busy := "$" + opts.PendingSignal
		if previous := toString(result["data-attr:aria-busy"]); previous != "" {
			busy = "(" + previous + ") || " + busy
		}
		result["data-attr:aria-busy"] = busy
	}
	return result
}

func truthyAttr(value any) bool {
	switch value := value.(type) {
	case bool:
		return value
	case string:
		return strings.TrimSpace(value) != "" && strings.TrimSpace(value) != "false"
	default:
		return value != nil
	}
}

func formAttributes(opts FormOptions, attrs templ.Attributes) templ.Attributes {
	result := templ.Attributes{}
	for key, value := range attrs {
		result[key] = value
	}
	if opts.PendingSignal != "" {
		result[dataStarIndicatorAttribute(opts.PendingSignal)] = ""
		result["data-attr:aria-busy"] = "$" + opts.PendingSignal
	}
	return result
}
