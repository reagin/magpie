package codex

import "slices"

// builtinProviders are the providers Codex knows without a table of
// config.toml (model-provider-info built_in_model_providers).
var builtinProviders = []string{"openai", "amazon-bedrock", "amazon-bedrock-runtime", "gcp", "ollama", "lmstudio"}

// ProviderKnown says whether the Codex of a folder can run on the
// provider p: a table of config.toml's [model_providers], or a built-in.
func ProviderKnown(home, p string) bool {
	if slices.Contains(builtinProviders, p) {
		return true
	}
	_, ok := ReadConfig(home).Providers[p]
	return ok
}
