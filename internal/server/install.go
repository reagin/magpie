package server

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider"
)

// installCmd is `magpie install <cli>`: magpie's own copy of a CLI a
// subscription runs through, downloaded or brought up to date ahead of a
// sign-in, which would download it too. It needs no gateway set up.
func installCmd(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: magpie install <%s>", strings.Join(provider.ManagedCLIs, "|"))
	}
	ignored, err := appdir.CheckEnv()
	if err != nil {
		return err
	}
	for _, v := range ignored {
		fmt.Fprintf(os.Stderr, "magpie: ignoring %s: not an absolute path\n", v)
	}
	netproxy.Install()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Printf("installing %s…\n", args[0])
	path, version, err := provider.InstallManagedCLI(ctx, args[0])
	if err != nil {
		return err
	}
	fmt.Printf("%s %s: %s\n", args[0], version, path)
	return nil
}
