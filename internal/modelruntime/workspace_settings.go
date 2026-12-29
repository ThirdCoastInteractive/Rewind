package modelruntime

// WorkspaceSetting identifies settings with revision checks in the self-hosted
// model workspace. The generic settings API must not write these values.
func WorkspaceSetting(key string) bool {
	if key == "agent.context_tokens" || key == "gpu.reserve_mb" {
		return true
	}
	for _, setting := range RoleSettings {
		if setting == key {
			return true
		}
	}
	return false
}
