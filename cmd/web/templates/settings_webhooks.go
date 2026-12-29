package templates

import (
	"strings"

	"github.com/a-h/templ"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// webhookHeaderNameAttrs keeps the name field from being treated as a username.
func webhookHeaderNameAttrs() templ.Attributes {
	return templ.Attributes{
		"autocomplete":   "off",
		"spellcheck":     "false",
		"autocapitalize": "off",
		"data-1p-ignore": "true",
		"data-lpignore":  "true",
		"data-bwignore":  "true",
		"data-form-type": "other",
	}
}

// webhookHeaderValueAttrs keeps the value masked. readonly blocks browser
// login autofill until the field is focused. The type stays password.
func webhookHeaderValueAttrs() templ.Attributes {
	return templ.Attributes{
		"autocomplete":   "new-password",
		"spellcheck":     "false",
		"readonly":       "readonly",
		"onfocus":        "this.removeAttribute('readonly')",
		"data-1p-ignore": "true",
		"data-lpignore":  "true",
		"data-bwignore":  "true",
		"data-form-type": "other",
	}
}

type webhookEventGroup struct {
	Label  string
	Events []string
}

func webhookEventGroups() []webhookEventGroup {
	order := make([]string, 0)
	buckets := map[string][]string{}
	for _, event := range webhooks.EventChoices() {
		group := event
		if dot := strings.Index(event, "."); dot > 0 {
			group = event[:dot]
		}
		if _, ok := buckets[group]; !ok {
			order = append(order, group)
		}
		buckets[group] = append(buckets[group], event)
	}
	out := make([]webhookEventGroup, 0, len(order))
	for _, name := range order {
		out = append(out, webhookEventGroup{
			Label:  strings.ToUpper(name),
			Events: buckets[name],
		})
	}
	return out
}

func webhookEventOn(selected []string, event string) bool {
	for _, item := range selected {
		if item == "*" || item == event {
			return true
		}
	}
	return false
}

func webhookEventLabel(event string) string {
	name := event
	if dot := strings.Index(event, "."); dot >= 0 && dot < len(event)-1 {
		name = event[dot+1:]
	}
	return strings.ReplaceAll(name, "_", " ")
}
