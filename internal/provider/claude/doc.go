// Package claude is a claude.ai account's side of Claude Code apart from
// the provider list that holds the account: its sign-in and the tokens
// Claude Code keeps (auth.go, signin.go, setup_token.go, token_env.go),
// the config folders and lock it uses (dirs.go, lock.go), its proxy
// settings (proxy_env.go), the usage and limits it reports, from its CLI
// or the usage endpoint (usage_cli.go, limits.go, extra.go, out_soon.go,
// said_out.go), the models it offers (code_models.go, code_catalog.go)
// and probing whether it runs (probe.go). The gateway's backend/claude
// runs Claude Code for a request; this package keeps and reads the
// account. A gateway file that imports both names this one
// providerclaude.
package claude
