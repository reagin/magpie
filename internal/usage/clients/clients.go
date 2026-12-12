// Package clients names the agents and apps whose requests the gateway
// knows: the desktop app's agent list, which the gateway build has none
// of, kept as a table here.
package clients

import (
	"slices"

	"github.com/yetone/magpie/internal/usage"
)

// Client is an agent or app as its requests name it, and as the pages
// draw it.
type Client struct {
	ID    string
	Name  string   // as people know it (Claude Code); "" for its id
	Icon  string   // its logo, by the pages' icon name
	Names []string // its id and aliases, which a record may already carry
	UA    []string // what its User-Agent begins with
}

// Known is the table as usage.Agents lists it, for usage.AgentOf and
// usage.AgentName.
func Known() []usage.Known {
	out := make([]usage.Known, len(list))
	for i, c := range list {
		out[i] = usage.Known{ID: c.ID, Name: c.Name, Names: c.Names, UA: c.UA}
	}
	return out
}

// All is the table, for the pages that draw each agent by its name and
// logo (usageapi.Clients).
func All() []Client {
	return slices.Clone(list)
}

// Icon is the logo the pages draw the agent id with, "" for one not in
// the table.
func Icon(id string) string {
	for _, c := range list {
		if c.ID == id {
			return c.Icon
		}
	}
	return ""
}

// list is in the desktop app's order: magpie's own agents, then the
// apps it knows only as clients.
var list = []Client{
	{ID: "claude", Name: "Claude Code", Icon: "claudecode-color", Names: []string{"claude", "cc", "claude-code"}, UA: []string{"claude-cli", "claude-code"}},
	{ID: "cc-haha", Icon: "cc-haha", Names: []string{"cc-haha"}},
	{ID: "claude-desktop", Name: "Claude Desktop", Icon: "claude-color", Names: []string{"claude-desktop", "claude-app"}},
	{ID: "claude-science", Name: "Claude Science", Icon: "claude-color", Names: []string{"claude-science", "operon", "science"}},
	{ID: "codex", Name: "Codex", Icon: "codex-color", Names: []string{"codex"}, UA: []string{"codex", "acp-extension-codex"}},
	{ID: "gemini", Name: "Gemini CLI", Icon: "geminicli-color", Names: []string{"gemini", "gemini-cli"}, UA: []string{"geminicli", "gemini-cli"}},
	{ID: "agy", Name: "Antigravity CLI", Icon: "antigravity-color", Names: []string{"agy", "antigravity-cli"}},
	{ID: "dim", Name: "Dim", Icon: "dim-color", Names: []string{"dim", "dima", "dimcode-alpha"}},
	{ID: "antigravity", Name: "Antigravity", Icon: "antigravity-color", Names: []string{"antigravity", "antigravity-app", "agy-app"}},
	{ID: "opencode", Name: "OpenCode", Icon: "opencode", Names: []string{"opencode", "oc"}, UA: []string{"opencode"}},
	{ID: "openchamber", Name: "OpenChamber", Icon: "openchamber", Names: []string{"openchamber", "chamber"}},
	{ID: "mimocode", Name: "MiMo Code", Icon: "mimocode", Names: []string{"mimocode", "mimo"}, UA: []string{"mimocode"}},
	{ID: "deveco", Name: "DevEco Code", Icon: "deveco-color", Names: []string{"deveco"}, UA: []string{"deveco"}},
	{ID: "pi", Name: "Pi", Icon: "pi", Names: []string{"pi"}, UA: []string{"pi-"}},
	{ID: "stepcode", Name: "StepCode", Icon: "stepfun", Names: []string{"stepcode", "step"}, UA: []string{"stepcode"}},
	{ID: "mothx", Name: "MothX", Icon: "mothx", Names: []string{"mothx", "vibecoding"}},
	{ID: "penguin", Name: "PenguinHarness", Icon: "penguin-color", Names: []string{"penguin", "penguin-harness", "penguinharness"}},
	{ID: "aside", Name: "Aside", Icon: "aside", Names: []string{"aside"}},
	{ID: "omo", Name: "OmO", Icon: "omo", Names: []string{"omo", "oh-my-openagent", "omo-ai"}},
	{ID: "prime-agent", Name: "Prime Agent", Icon: "prime-agent", Names: []string{"prime-agent"}},
	{ID: "mu", Icon: "mu", Names: []string{"mu", "mu-agent"}},
	{ID: "feynman", Name: "Feynman", Icon: "feynman", Names: []string{"feynman"}},
	{ID: "goose", Name: "Goose", Icon: "goose", Names: []string{"goose"}, UA: []string{"goose"}},
	{ID: "cursor", Name: "Cursor CLI", Icon: "cursor", Names: []string{"cursor", "cursor-agent"}, UA: []string{"cursor"}},
	{ID: "cursor-local", Name: "Cursor Private Inference", Icon: "cursor", Names: []string{"cursor-local", "cursor-private-inference"}},
	{ID: "zed", Name: "Zed", Icon: "zed", Names: []string{"zed"}, UA: []string{"zed"}},
	{ID: "vscode", Name: "VS Code", Icon: "vscode", Names: []string{"vscode", "vs-code", "copilot-chat", "vscode-chat"}, UA: []string{"githubcopilotchat", "vscode_agent_host"}},
	{ID: "vscode-insiders", Name: "VS Code Insiders", Icon: "vscode", Names: []string{"vscode-insiders", "vs-code-insiders", "code-insiders"}},
	{ID: "vscodium", Name: "VSCodium", Icon: "vscode", Names: []string{"vscodium", "codium", "vscodium-chat"}},
	{ID: "zoo-code", Name: "Zoo Code", Icon: "zoo-code", Names: []string{"zoo-code", "zoocode", "zoo"}},
	{ID: "copilot-jetbrains", Name: "Copilot (JetBrains)", Icon: "githubcopilot", Names: []string{"copilot-jetbrains", "jetbrains", "jetbrains-copilot", "copilot-idea", "copilot-intellij", "intellij", "idea"}},
	{ID: "air", Name: "JetBrains Air", Icon: "air", Names: []string{"air", "jetbrains-air"}},
	{ID: "air-ide", Name: "Air (JetBrains IDEs)", Icon: "air", Names: []string{"air-ide", "air-plugin", "air-in-ides", "jetbrains-acp"}},
	{ID: "copilot", Name: "Copilot CLI", Icon: "githubcopilot", Names: []string{"copilot", "gh-copilot"}, UA: []string{"copilot", "github-copilot"}},
	{ID: "copilot-app", Name: "GitHub Copilot", Icon: "copilot-app", Names: []string{"copilot-app"}, UA: []string{"github-app"}},
	{ID: "crush", Name: "Crush", Icon: "crush", Names: []string{"crush"}, UA: []string{"crush"}},
	{ID: "dsh", Name: "DeepSeek Harness", Icon: "deepseek-color", Names: []string{"dsh", "deepseek-harness"}, UA: []string{"deepseek-harness"}},
	{ID: "ds-bot", Name: "DS Bot", Icon: "deepseek-color", Names: []string{"ds-bot", "dsbot", "deepseek-bot"}},
	{ID: "reasonix", Name: "Reasonix Studio", Icon: "reasonix-color", Names: []string{"reasonix", "reasonix-studio"}, UA: []string{"reasonix"}},
	{ID: "commandcode", Name: "Command Code", Icon: "commandcode", Names: []string{"commandcode", "command-code", "cmd"}, UA: []string{"command-code", "commandcode"}},
	{ID: "fx", Icon: "fx", Names: []string{"fx"}},
	{ID: "omp", Icon: "omp", Names: []string{"omp", "oh-my-pi"}, UA: []string{"oh-my-pi"}},
	{ID: "devin", Name: "Devin", Icon: "devin", Names: []string{"devin"}},
	{ID: "hermes", Name: "Hermes Agent", Icon: "hermes", Names: []string{"hermes", "hermes-agent"}, UA: []string{"hermes-agent"}},
	{ID: "morph", Name: "Mister Morph", Icon: "mistermorph-color", Names: []string{"morph", "mistermorph", "mister-morph"}, UA: []string{"mistermorph"}},
	{ID: "kimi", Name: "Kimi Code", Icon: "kimi", Names: []string{"kimi", "kimi-code", "kimi-cli"}, UA: []string{"kimicli", "kimi-code-cli"}},
	{ID: "qwen", Name: "Qwen Code", Icon: "qwen-color", Names: []string{"qwen", "qwen-code", "qwen-cli"}, UA: []string{"qwencode"}},
	{ID: "muse", Name: "Muse Code", Icon: "meta-color", Names: []string{"muse", "muse-code", "musecode"}, UA: []string{"muse-build", "muse-code"}},
	{ID: "oi", Icon: "oi", Names: []string{"oi"}},
	{ID: "empryo", Name: "Empryo", Icon: "empryo-color", Names: []string{"empryo", "soulforge"}},
	{ID: "nanobot", Icon: "nanobot-color", Names: []string{"nanobot", "nanobot-ai"}, UA: []string{"nanobot"}},
	{ID: "miniq", Name: "miniQ", Icon: "miniq-color", Names: []string{"miniq"}},
	{ID: "paimon", Name: "Paimon", Icon: "paimon", Names: []string{"paimon"}, UA: []string{"paimon/"}},
	{ID: "ante", Name: "Ante", Icon: "generic", Names: []string{"ante"}},
	{ID: "astrbot", Name: "AstrBot", Icon: "astrbot", Names: []string{"astrbot"}},
	{ID: "qwenpaw", Name: "QwenPaw", Icon: "qwenpaw", Names: []string{"qwenpaw"}},
	{ID: "openclaw", Name: "OpenClaw", Icon: "openclaw", Names: []string{"openclaw"}},
	{ID: "jcode", Icon: "jcode", Names: []string{"jcode"}},
	{ID: "vibe", Name: "Mistral Vibe", Icon: "mistral-color", Names: []string{"vibe", "mistral-vibe"}, UA: []string{"mistral-vibe"}},
	{ID: "bub", Name: "Bub", Icon: "bub", Names: []string{"bub"}},
	{ID: "minimax-code", Name: "MiniMax Code", Icon: "minimax-color", Names: []string{"minimax-code", "mcode"}, UA: []string{"minimax-code", "minimaxcode"}},
	{ID: "droid", Name: "Droid", Icon: "factory", Names: []string{"droid", "factory", "factory-droid"}, UA: []string{"factory-cli"}},
	{ID: "cline", Name: "Cline", Icon: "cline", Names: []string{"cline", "cline-cli"}, UA: []string{"cline"}},
	{ID: "qoder", Name: "Qoder", Icon: "qoder", Names: []string{"qoder", "qodercli", "qoder-cli"}},
	{ID: "qoder-cn", Name: "Qoder CN", Icon: "qoder", Names: []string{"qoder-cn", "qoderclicn", "qodercn", "qodercn-cli"}},
	{ID: "grok", Name: "Grok Build", Icon: "xai", Names: []string{"grok", "grok-build", "grok-cli"}, UA: []string{"grok-shell", "grok-pager", "xai-grok-build"}},
	{ID: "kigi", Name: "Kigi", Icon: "kigi", Names: []string{"kigi", "kigi-cli"}, UA: []string{"kigi"}},
	{ID: "grok-app", Name: "Grok App", Icon: "grok", Names: []string{"grok-app", "grokapp"}},
	{ID: "zcode", Name: "ZCode", Icon: "zcode", Names: []string{"zcode", "z-code"}, UA: []string{"zcode"}},
	{ID: "workbuddy", Name: "WorkBuddy", Icon: "workbuddy-color", Names: []string{"workbuddy", "work-buddy"}, UA: []string{"workbuddy"}},
	{ID: "workbuddy-ai", Name: "WorkBuddy AI", Icon: "workbuddy-color", Names: []string{"workbuddy-ai", "workbuddy-intl", "workbuddyai"}, UA: []string{"workbuddy-ai"}},
	{ID: "codebuddy", Name: "CodeBuddy", Icon: "codebuddy-color", Names: []string{"codebuddy", "codebuddy-code", "cbc"}, UA: []string{"codebuddy"}},
	{ID: "pencil", Name: "Pencil", Icon: "generic", Names: []string{"pencil", "pen.dev", "pen-dev", "pendev"}},
	{ID: "paseo", Name: "Paseo", Icon: "paseo", Names: []string{"paseo", "getpaseo"}},
	{ID: "openpencil", Name: "OpenPencil", Icon: "generic", Names: []string{"openpencil", "open-pencil", "openpencil-desktop"}},
	{ID: "openbot", Name: "OpenBot", Icon: "openbot", Names: []string{"openbot", "open-bot"}},
	{ID: "craft-agents", Name: "Craft Agents", Icon: "craft-agents-color", Names: []string{"craft-agents", "craft", "craftagents", "craft-agent"}},
	{ID: "obsidian", Name: "Obsidian", Icon: "obsidian", Names: []string{"obsidian", "obsidian-copilot"}},
	{ID: "tuanjie-cowork", Name: "Tuanjie Cowork", Icon: "tuanjie-cowork-color", Names: []string{"tuanjie-cowork", "tuanjie", "tjcowork", "codely-cowork", "tuanjiecowork"}},
	{ID: "newmax", Name: "NewMax", Icon: "generic", Names: []string{"newmax", "newmax-ai", "newmaxai"}},
	{ID: "popagent", Name: "PopAgent", Icon: "popagent", Names: []string{"popagent", "pop-agent", "popagent-ai"}, UA: []string{"popagent"}},
	{ID: "pi-desktop", Name: "PI-Desktop", Icon: "pi-desktop", Names: []string{"pi-desktop"}, UA: []string{"pi-desktop"}},
	{ID: "liveagent", Name: "LiveAgent", Icon: "liveagent-color", Names: []string{"liveagent", "live-agent", "k-brain", "kbrain"}},
	{ID: "raycast", Name: "Raycast", Icon: "raycast", Names: []string{"raycast", "raycast-ai"}},
	{ID: "tinycast", Name: "Tinycast", Icon: "tinycast", Names: []string{"tinycast"}, UA: []string{"tinycast"}},
	{ID: "wox", Name: "Wox", Icon: "wox", Names: []string{"wox"}, UA: []string{"wox"}},
	{ID: "kirocrew", Name: "Kiro Crew", Icon: "generic", Names: []string{"kirocrew", "kiro-crew", "crew"}},
	{ID: "t3code", Name: "T3 Code", Icon: "t3code", Names: []string{"t3code", "t3", "t3-code"}},
	{ID: "orca", Name: "Orca", Icon: "orca", Names: []string{"orca"}, UA: []string{"orca_desktop"}},
	{ID: "openmausbot", Name: "OpenMausBot", Icon: "openmausbot-color", Names: []string{"openmausbot", "omb", "openmaus", "open-maus-bot"}},
	{ID: "avibe", Name: "Avibe", Icon: "avibe", Names: []string{"avibe", "vibe", "vibey", "avibe-os"}},
	{ID: "kun", Name: "Kun", Icon: "kun", Names: []string{"kun"}},
	{ID: "nowledge-mem", Name: "Nowledge Mem", Icon: "nowledge-mem", Names: []string{"nowledge-mem"}},
	{ID: "hanako", Name: "OpenHanako", Icon: "hanako", Names: []string{"hanako", "openhanako", "hana", "hanaagent"}, UA: []string{"hanaagent"}},
	{ID: "atomcode", Name: "AtomCode", Icon: "atomcode", Names: []string{"atomcode"}, UA: []string{"atomcode"}},
	{ID: "open-code-review", Name: "Open Code Review", Icon: "open-code-review", Names: []string{"open-code-review"}, UA: []string{"open-code-review"}},
	{ID: "snow", Name: "Snow CLI", Icon: "snow", Names: []string{"snow", "snow-cli", "snow-ai", "snow-app"}},
	{ID: "alma", Name: "Alma", Icon: "alma", Names: []string{"alma"}, UA: []string{"alma"}},
	{ID: "shelley", Name: "Shelley", Icon: "shelley-color", Names: []string{"shelley"}, UA: []string{"shelley"}},
	{ID: "cindy", Name: "Cindy", Icon: "cindy", Names: []string{"cindy"}, UA: []string{"cindy"}},
	{ID: "aionui", Name: "AionUi", Icon: "aionui", Names: []string{"aionui"}},
	{ID: "cherrystudio", Name: "Cherry Studio", Icon: "cherrystudio-color", Names: []string{"cherrystudio", "cherry-studio"}},
	{ID: "lody", Name: "Lody", Icon: "lody", Names: []string{"lody"}, UA: []string{"lody"}},
	{ID: "magpie", Icon: "magpie", Names: []string{"magpie"}, UA: []string{"magpie"}},
	{ID: "curl", Icon: "curl", Names: []string{"curl"}, UA: []string{"curl"}},
	{ID: "lobehub", Name: "LobeHub", Icon: "lobehub-color", Names: []string{"lobehub"}, UA: []string{"lobehub"}},
	{ID: "flowdown", Name: "FlowDown", Icon: "flowdown-color", Names: []string{"flowdown"}, UA: []string{"flowdown"}},
	{ID: "bob", Name: "Bob", Icon: "bob-color", Names: []string{"bob"}, UA: []string{"bob/"}},
	{ID: "dimcode", Name: "DimCode", Icon: "dim-color", Names: []string{"dimcode"}, UA: []string{"dimagent", "dimcode"}},
	{ID: "kimi-code-desktop", Name: "Kimi Code Desktop", Icon: "kimi-code-desktop", Names: []string{"kimi-code-desktop"}, UA: []string{"kimi-code-desktop"}},
	{ID: "kettu", Name: "Kettu", Icon: "kettu-color", Names: []string{"kettu"}, UA: []string{"kettu"}},
	{ID: "raft", Name: "Raft", Icon: "generic", Names: []string{"raft"}},
	{ID: "amp", Name: "Amp", Icon: "amp-color", Names: []string{"amp"}},
	{ID: "catpaw", Name: "CatPaw", Icon: "catpaw", Names: []string{"catpaw"}},
	{ID: "infinitary", Name: "Infinitary", Icon: "infinitary-color", Names: []string{"infinitary"}},
	{ID: "proval", Name: "Proval", Icon: "proval-color", Names: []string{"proval"}},
	{ID: "memory", Name: "Memory", Icon: "memory", Names: []string{"memory"}},
	{ID: "hindsight", Name: "Hindsight", Icon: "hindsight", Names: []string{"hindsight", "hindsight-agent"}, UA: []string{"hindsight"}},
}
