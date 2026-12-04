package provider

// genericProviders 覆盖除 6 个专用适配器之外的工具。
// 路径是常见约定；找不到就跳过，不会报错。新增工具只需要在这里加一行。
func genericProviders() []Provider {
	defs := []Generic{
		{Key: "amp", DisplayName: "Amp", ProviderName: "amp", RootPaths: []string{"~/.amp", "~/.config/amp", "~/.local/share/amp"}},
		{Key: "antigravity", DisplayName: "Antigravity", ProviderName: "google", RootPaths: []string{"~/.antigravity", "~/.config/antigravity"}},
		{Key: "cline", DisplayName: "Cline", ProviderName: "anthropic", RootPaths: []string{"~/.cline", "~/Documents/Cline", "~/.config/cline"}},
		{Key: "cline-cli", DisplayName: "Cline CLI", ProviderName: "anthropic", RootPaths: []string{"~/.cline-cli", "~/.config/cline-cli"}},
		{Key: "codebuff", DisplayName: "Codebuff", ProviderName: "codebuff", RootPaths: []string{"~/.codebuff", "~/.config/codebuff"}},
		{Key: "codewhale", DisplayName: "CodeWhale", ProviderName: "codewhale", RootPaths: []string{"~/.codewhale", "~/.config/codewhale"}},
		{Key: "command-code", DisplayName: "Command Code", ProviderName: "command-code", RootPaths: []string{"~/.commandcode", "~/.config/commandcode"}},
		{Key: "crush", DisplayName: "Crush", ProviderName: "crush", RootPaths: []string{"~/.crush", "~/.config/crush"}},
		{Key: "cursor-agent", DisplayName: "Cursor Agent", ProviderName: "cursor", RootPaths: []string{"~/.cursor-agent", "~/.config/cursor-agent"}},
		{Key: "deepseek-harness", DisplayName: "DeepSeek Harness", ProviderName: "deepseek", RootPaths: []string{"~/.dsh", "~/.deepseek", "~/.config/dsh"}},
		{Key: "devin", DisplayName: "Devin", ProviderName: "devin", RootPaths: []string{"~/.devin", "~/.config/devin"}},
		{Key: "droid", DisplayName: "Droid", ProviderName: "droid", RootPaths: []string{"~/.droid", "~/.factory", "~/.config/droid"}},
		{Key: "forge", DisplayName: "Forge", ProviderName: "forge", RootPaths: []string{"~/.forge", "~/.config/forge"}},
		{Key: "goose", DisplayName: "Goose", ProviderName: "goose", RootPaths: []string{"~/.config/goose", "~/.local/share/goose"}},
		{Key: "grok-bot", DisplayName: "Grok Bot", ProviderName: "xai", RootPaths: []string{"~/.grok", "~/.config/grok"}},
		{Key: "grok-build", DisplayName: "Grok Build", ProviderName: "xai", RootPaths: []string{"~/.grok-build"}},
		{Key: "hermes", DisplayName: "Hermes Agent", ProviderName: "hermes", RootPaths: []string{"~/.hermes", "~/.config/hermes"}},
		{Key: "ibm-bob", DisplayName: "IBM Bob", ProviderName: "ibm", RootPaths: []string{"~/.bob", "~/.config/ibm-bob"}},
		{Key: "kilocode", DisplayName: "KiloCode", ProviderName: "kilocode", RootPaths: []string{"~/.kilocode", "~/.config/kilocode"}},
		{Key: "kimi", DisplayName: "Kimi", ProviderName: "moonshot", RootPaths: []string{"~/.kimi", "~/.config/kimi"}},
		{Key: "kimi-code", DisplayName: "Kimi Code", ProviderName: "moonshot", RootPaths: []string{"~/.kimi-code"}},
		{Key: "kiro", DisplayName: "Kiro", ProviderName: "kiro", RootPaths: []string{"~/.kiro", "~/.config/kiro"}},
		{Key: "lingtai", DisplayName: "LingTai TUI", ProviderName: "lingtai", RootPaths: []string{"~/.lingtai"}},
		{Key: "mistral-vibe", DisplayName: "Mistral Vibe", ProviderName: "mistral", RootPaths: []string{"~/.vibe", "~/.mistral", "~/.config/vibe"}},
		{Key: "mux", DisplayName: "Mux", ProviderName: "mux", RootPaths: []string{"~/.mux", "~/.config/mux"}},
		{Key: "omp", DisplayName: "OMP", ProviderName: "omp", RootPaths: []string{"~/.omp", "~/.config/omp"}},
		{Key: "open-design", DisplayName: "Open Design", ProviderName: "open-design", RootPaths: []string{"~/.open-design"}},
		{Key: "openclaude", DisplayName: "OpenClaude", ProviderName: "anthropic", RootPaths: []string{"~/.openclaude", "~/.config/openclaude"}},
		{Key: "openclaw", DisplayName: "OpenClaw", ProviderName: "openclaw", RootPaths: []string{"~/.openclaw", "~/.config/openclaw"}},
		{Key: "pi", DisplayName: "Pi", ProviderName: "pi", RootPaths: []string{"~/.pi", "~/.config/pi"}},
		{Key: "qwen", DisplayName: "Qwen", ProviderName: "qwen", RootPaths: []string{"~/.qwen", "~/.config/qwen"}},
		{Key: "quickdesk", DisplayName: "Quick Desktop", ProviderName: "quickdesk", RootPaths: []string{"~/.quickdesk"}},
		{Key: "warp", DisplayName: "Warp", ProviderName: "warp", RootPaths: []string{"~/.warp", "~/Library/Application Support/dev.warp.Warp-Stable"}},
		{Key: "zcode", DisplayName: "ZCode", ProviderName: "zcode", RootPaths: []string{"~/.zcode"}},
		{Key: "zed", DisplayName: "Zed", ProviderName: "zed", RootPaths: []string{"~/.zed", "~/Library/Application Support/Zed", "~/.local/share/zed"}},
		{Key: "zerostack", DisplayName: "Zerostack", ProviderName: "zerostack", RootPaths: []string{"~/.zerostack"}},
	}
	out := make([]Provider, 0, len(defs))
	for i := range defs {
		out = append(out, &defs[i])
	}
	return out
}