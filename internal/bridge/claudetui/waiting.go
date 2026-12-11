package claudetui

import (
	"fmt"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/tuidrive"
)

// undrawn is why a Claude Code that drew nothing hasn't: what it runs
// meanwhile. A Claude Code held by a command with no time limit, with
// nothing on its screen, was told only "0 bytes read" (sowhynot).
func (s *shim) undrawn() string {
	cmds, rss, ok := s.Waiting()
	if !ok {
		return ""
	}
	if len(cmds) == 0 {
		return fmt.Sprintf("it runs no command, %d MiB resident", rss>>10)
	}
	var names []string
	for _, c := range cmds[:min(len(cmds), 3)] {
		names = append(names, fmt.Sprintf("%s (for %s)", tuidrive.Program(c.Args), c.Age.Round(time.Second)))
	}
	return fmt.Sprintf("it waits on %s, %d MiB resident", strings.Join(names, ", "), rss>>10)
}
