package protocol

// ValidThinkingLevel accepts explicit overrides. Omission means inheritance.
func ValidThinkingLevel(level string) bool {
	switch level {
	case "off", "minimal", "low", "medium", "high", "xhigh":
		return true
	default:
		return false
	}
}
