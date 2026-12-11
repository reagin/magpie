package codex

import (
	"context"
	"log"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/codex"
)

// autoResetTimeout bounds the look at an account's week and the reset.
var autoResetTimeout = 20 * time.Second

// AutoResetOf spends one of agent's account user's resets if its rules
// let it, and says whether the windows started again.
func AutoResetOf(ctx context.Context, agent, user string) (codex.ResetOutcome, bool) {
	ctx, cancel := context.WithTimeout(ctx, autoResetTimeout)
	defer cancel()
	out, err := provider.AutoUseCodexReset(ctx, user)
	who := user // the log names it as the user does, and by its own name
	if n := provider.AccountLabelOf(agent, user); n != "" {
		who = n + " (" + user + ")"
	}
	switch {
	case err != nil:
		log.Printf("%s reset for %s not used: %v", agent, who, err)
	case out.Code == "reset":
		log.Printf("%s reset used for %s, its week used up: %s", agent, who, out.Text())
	case out.Code != "":
		log.Printf("%s reset for %s not used: %s", agent, who, out.Text())
	}
	return out, err == nil && out.Code == "reset"
}
