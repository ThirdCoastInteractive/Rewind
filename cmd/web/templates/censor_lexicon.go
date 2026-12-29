package templates

import (
	"fmt"
	"net/url"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/censor"
)

type censorWordGroup struct {
	Title, Note string
	Words       []censor.Entry
}

func censorWordGroups(values runtimecfg.Snapshot) []censorWordGroup {
	extra := settingString(values["censor.extra"])
	allow := settingString(values["censor.allow"])
	moderate, _ := values["censor.moderate"].(bool)
	mild, _ := values["censor.mild"].(bool)
	groups := map[string]*censorWordGroup{
		"strong":   {Title: "Strong", Note: "Covered by default unless removed."},
		"slur":     {Title: "Slurs", Note: "Covered by default unless removed."},
		"moderate": {Title: "Moderate words and abbreviations", Note: "Optional for speech. Add individual words or enable the group in Processing & exports."},
		"mild":     {Title: "Mild", Note: "Including mild words also covers moderate words."},
		"extra":    {Title: "Added", Note: "Words you added. Remove deletes them."},
	}
	order := []string{"strong", "slur", "moderate", "mild", "extra"}
	for _, word := range censor.Catalog(censor.Options{Moderate: moderate, Mild: mild, Extra: extra, Allow: allow}) {
		if group := groups[word.List]; group != nil {
			group.Words = append(group.Words, word)
		}
	}
	out := make([]censorWordGroup, 0, len(order))
	for _, name := range order {
		if len(groups[name].Words) == 0 {
			continue
		}
		out = append(out, *groups[name])
	}
	return out
}

func censorWordAction(word censor.Entry) string {
	action := "remove"
	if word.Removed {
		action = "restore"
	} else if !word.Active {
		action = "add"
	}
	return fmt.Sprintf("@post('/api/settings/censor-lexicon?section=processing&action=%s&word=%s')", action, url.QueryEscape(word.Word))
}

func censorWordLabel(word censor.Entry) string {
	if !word.Active && !word.Removed {
		return "Add " + word.Word + " to the filter"
	}
	if word.Removed {
		return "Put " + word.Word + " back on the filter"
	}
	return "Remove " + word.Word + " from the filter"
}

func censorWordStyle(word censor.Entry) string {
	if word.Removed {
		return "opacity:.55;text-decoration:line-through"
	}
	if !word.Active {
		return "opacity:.75"
	}
	return ""
}

func settingString(v any) string {
	s, _ := v.(string)
	return s
}
