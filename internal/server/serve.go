package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/claudecode"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/pluginrt"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// serve runs the gateway until SIGINT or SIGTERM. A SIGTERM first lets the
// requests in flight finish, for up to MAGPIE_DRAIN.
func serve(version string) error {
	makeDirs()
	settings.Migrate()
	if _, err := pluginrt.Settle(); err != nil {
		log.Printf("magpie: plugins.yml: %v", err)
	}
	if _, err := pluginrt.Refresh(); err != nil {
		log.Printf("magpie: plugins.yml: %v", err)
	}
	if _, err := provider.FoldCopies(); err != nil {
		log.Printf("magpie: providers.json: %v", err)
	}
	if err := provider.HealRenamed(); err != nil {
		log.Printf("magpie: renamed providers: %v", err)
	}
	plugin.ServePages(true)
	gateway.Serves = "serve"
	// the Claude Code the Claude subscription bridge runs, kept at its
	// newest release when magpie downloaded it
	gateway.WhileServing = append(gateway.WhileServing, claudecode.KeepCurrent)
	// an account stopped for a while is used again once its time is up
	gateway.WhileServing = append(gateway.WhileServing, func(ctx context.Context) {
		provider.KeepTimedOffWoken(ctx, func() {})
	})

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	// the container's PID 1 reaps what the plugin hosts and CLIs leave
	go proc.KeepReaping(ctx)
	catalog.Seed()
	go catalog.KeepFresh()

	s := gateway.New()
	go stopOnSignal(s, stop)
	log.Printf("magpie %s: gateway on %s", version, gateway.URL())
	if err := provider.FileError(); err != nil {
		log.Printf("magpie: %v", err)
	}
	return s.ListenAndServe(ctx)
}

// stopOnSignal ends the gateway on SIGINT or SIGTERM, draining on SIGTERM.
func stopOnSignal(s *gateway.Server, stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	sig := <-ch
	if sig == syscall.SIGTERM {
		if grace := drainGrace(); grace > 0 {
			log.Printf("magpie: SIGTERM, finishing the requests in flight (up to %s)", grace)
			s.Drain(grace)
		}
	}
	stop()
}

// defaultDrain is how long a SIGTERM waits for the requests in flight when
// MAGPIE_DRAIN is unset: inside Docker's default 10s stop timeout.
const defaultDrain = 7 * time.Second

// drainGrace is MAGPIE_DRAIN, in seconds ("30") or as a duration ("90s").
func drainGrace() time.Duration {
	v := strings.TrimSpace(os.Getenv("MAGPIE_DRAIN"))
	if v == "" {
		return defaultDrain
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	log.Printf("magpie: MAGPIE_DRAIN=%q is neither seconds nor a duration; draining for %s", v, defaultDrain)
	return defaultDrain
}

// makeDirs makes the home and XDG folders the environment names, which a
// new volume lacks.
func makeDirs() {
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		d := os.Getenv(k)
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		if _, err := os.Stat(d); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(d, 0o700); err != nil {
				fmt.Fprintf(os.Stderr, "magpie: %s: %v\n", k, err)
			}
		}
	}
}
