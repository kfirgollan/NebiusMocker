package config

// SandboxConfig configures sandboxes: extra tenants, one per test agent,
// created through the /_mocker/sandboxes admin API or on first use of a
// sandbox token (docs/sandboxes.md).
type SandboxConfig struct {
	// AutoProvision creates a sandbox with default settings the first time
	// a gRPC request presents its token ("nmock-sandbox:<name>");
	// NEBIUS_MOCKER_SANDBOX_AUTO_PROVISION, default true. When false,
	// sandbox tokens only work for sandboxes created through the API.
	AutoProvision bool
}

func defaultSandbox() SandboxConfig { return SandboxConfig{AutoProvision: true} }

func sandboxParsers(c *SandboxConfig) []struct {
	name  string
	apply func(string) error
} {
	return []struct {
		name  string
		apply func(string) error
	}{
		{"SANDBOX_AUTO_PROVISION", func(v string) error { return parseBool(v, &c.AutoProvision) }},
	}
}
