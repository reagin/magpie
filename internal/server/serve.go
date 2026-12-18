package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yetone/magpie/frontend"
	"github.com/yetone/magpie/internal/admin"
	"github.com/yetone/magpie/internal/admin/api"
	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/gwbudget"
	"github.com/yetone/magpie/internal/gateway/gwmw"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/gateway/routes"
	"github.com/yetone/magpie/internal/mcp"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/plugin/middleware"
	"github.com/yetone/magpie/internal/privacy/masking"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/cursor"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/budget"
	"github.com/yetone/magpie/internal/usage/clients"
	"github.com/yetone/magpie/internal/usage/otlp"
	"github.com/yetone/magpie/internal/usage/usageapi"
)

// serve runs the gateway until SIGINT or SIGTERM. A SIGTERM first lets the
// requests in flight finish, for up to MAGPIE_DRAIN.
func serve(version string) error {
	softMemoryLimit()
	// a request's agent named by its User-Agent (Claude Code for
	// claude-cli), set before anything reads usage's agents once
	usage.Agents = clients.Known
	// and drawn by that name and its logo on the usage pages
	usageapi.Clients = func() []usageapi.Client {
		all := clients.All()
		out := make([]usageapi.Client, len(all))
		for i, c := range all {
			out[i] = usageapi.Client{ID: c.ID, Name: cmp.Or(c.Name, c.ID), Icon: c.Icon}
		}
		return out
	}
	makeDirs()
	settings.Migrate()
	// the usage log and the routing history into the requests folder,
	// before either is read or written
	if err := usage.MoveLog(); err != nil {
		log.Printf("magpie: usage log: %v", err)
	}
	if err := gateway.MoveHistory(); err != nil {
		log.Printf("magpie: routing history: %v", err)
	}
	// the Claude and ChatGPT sign-ins in magpie's own folder, before any
	// account is read (provider/account_homes.go)
	provider.UseOwnAccountHomes()
	installFeatures()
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
	// and the Cursor CLI the Cursor subscription runs, likewise
	gateway.WhileServing = append(gateway.WhileServing, cursor.KeepCurrent)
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

	creds, err := admin.CredentialsFromEnv()
	if err != nil {
		return err
	}
	s := gateway.New()
	s.Mount(admin.Prefix, admin.New(creds, api.Handler(s), frontend.FS()).Handler())
	// the allowances read in the background, as often as Settings says
	gateway.WhileServing = append(gateway.WhileServing, api.KeepQuotasRead)
	go stopOnSignal(s, stop)
	log.Printf("magpie %s: gateway listening on %s", version, gateway.Addr())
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
		if grace, _ := drainGrace(); grace > 0 {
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
func drainGrace() (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv("MAGPIE_DRAIN"))
	if v == "" {
		return defaultDrain, nil
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second, nil
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d, nil
	}
	return 0, fmt.Errorf("MAGPIE_DRAIN=%q: give seconds (30) or a duration (90s)", v)
}

// softMemoryLimit sets Go's soft memory limit (debug.SetMemoryLimit) to a
// quarter of the memory the process may use, softLimitFloor at least: Go
// sets none, so the heap grows to twice its live size before a collection,
// and a few large requests at once on a small server had the kernel kill
// the container. Under the limit Go collects sooner as the heap nears it;
// nothing is refused. A GOMEMLIMIT in the environment wins; memory not
// known sets none. One log line says which applies.
func softMemoryLimit() {
	limit, line := softLimitFor(os.Getenv("GOMEMLIMIT"), proc.MemLimit)
	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
	log.Print(line)
}

// softLimitFloor is the least soft limit, however small the container: a
// limit near the live heap of a gateway at rest has Go collecting all the
// time for no gain.
const softLimitFloor = 256 << 20

// softLimitFor is the limit softMemoryLimit sets, 0 for none, and its log
// line, for the GOMEMLIMIT the environment holds and the memory usable says
// the process may use (the cgroup's limit under MemTotal).
func softLimitFor(env string, usable func() (int64, string)) (int64, string) {
	if env != "" {
		return 0, fmt.Sprintf("magpie: memory limit GOMEMLIMIT=%s, from the environment", env)
	}
	n, why := usable()
	if n <= 0 {
		return 0, "magpie: no soft memory limit: the memory this process may use isn't known"
	}
	limit := max(n/4, softLimitFloor)
	return limit, fmt.Sprintf("magpie: soft memory limit %d MiB, a quarter of %d MiB (%s); GOMEMLIMIT sets another", limit>>20, n>>20, why)
}

// installFeatures registers what the gateway runs on its requests: masking,
// gateway keys' limits, the routing strategies besides Quota first, the JS
// gateway middleware plugins declare, the usage observers (the
// middleware's and OpenTelemetry's) and the MCP router. Each does nothing
// until its settings ask for it.
func installFeatures() {
	gwmw.Mask(masking.Masker{})
	gwbudget.Limit(budget.Limiter{})
	for name, s := range routes.Builtin {
		routes.Register(name, s)
	}
	gwmw.Use(middleware.Chain{})
	usage.Observe(middleware.Points())
	usage.Observe(otlp.New())
	mcpserver.MCPHub = mcp.Router
	mcpserver.Relayed = mcp.Relayed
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
