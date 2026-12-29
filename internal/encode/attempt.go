package encode

import "strings"

// classifyExportError maps a failure onto the shared budget.
// Unknown text is transient so a new message does not stop the queue forever.
// Deterministic failures stop on the first attempt. Transient failures stop
// on the third unchanged error.
func classifyExportError(errMsg string) (class string, cap int) {
	text := strings.ToLower(errMsg)
	switch {
	case strings.Contains(text, "missing source"),
		strings.Contains(text, "source file is missing"),
		strings.Contains(text, "source is missing"),
		strings.Contains(text, "no such file"),
		strings.Contains(text, "invalid document"),
		strings.Contains(text, "document is invalid"),
		strings.Contains(text, "censor audio"),
		strings.Contains(text, "failed censor"),
		strings.Contains(text, "censor failed"):
		return "deterministic", 1
	default:
		return "transient", 3
	}
}
