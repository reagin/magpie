package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// Loaded is how a plugin fared when the host loaded it.
type Loaded struct {
	Spec  string `json:"spec"`
	Error string `json:"error,omitempty"`
	// Provides are the provider ids its auth hooks sign in to
	Provides []string `json:"provides,omitempty"`
	// ServedBy is, for each of them another plugin signs in to and
	// serves, that plugin's spec: the host runs one plugin per provider
	// id (Prefer)
	ServedBy map[string]string `json:"servedBy,omitempty"`
	// Tools are the tools its tool hook gives (tools.go)
	Tools []Tool `json:"tools,omitempty"`
	// Searches are the web search APIs its search hook gives (search.go)
	Searches []SearchDef `json:"searches,omitempty"`
	// Files are, for a plugin added by its path, the files of its folder
	// the host loaded as modules (withFiles in host.js); none is unknown
	Files []string `json:"files,omitempty"`
}

// Clash is a provider id more than one plugin signs in to. The host runs
// one of them for it: the one the user picked (Prefer), else the last in
// plugins.json, as OpenCode does. The others' sign-in to it goes unused.
type Clash struct {
	ID string `json:"id"` // the provider id, OpenCode's
	By string `json:"by"` // the spec of the plugin that serves it
	// With are the other plugins that sign in to it
	With []string `json:"with"`
}

// Clashes are the provider ids each loaded plugin shares with another,
// by the plugin's spec.
func Clashes(loaded []Loaded) map[string][]Clash {
	who := map[string][]string{}
	var ids []string
	for _, l := range loaded {
		for _, id := range l.Provides {
			if who[id] == nil {
				ids = append(ids, id)
			}
			who[id] = append(who[id], l.Spec)
		}
	}
	out := map[string][]Clash{}
	for _, id := range ids {
		specs := who[id]
		if len(specs) < 2 {
			continue
		}
		by := ""
		for _, l := range loaded {
			if slices.Contains(specs, l.Spec) && l.ServedBy[id] == "" {
				by = l.Spec
			}
		}
		for _, s := range specs {
			out[s] = append(out[s], Clash{ID: id, By: by, With: slices.DeleteFunc(slices.Clone(specs), func(x string) bool { return x == s })})
		}
	}
	return out
}

// hostFile is host.js written where Bun can run it.
func hostFile() (string, error) { return hostScript("host", hostJS) }

// hostScript is a script of the host written where Bun can run it, named
// by what it holds.
func hostScript(name string, js []byte) (string, error) {
	sum := sha256.Sum256(js)
	dir := filepath.Join(filepath.Dir(catalog.CachePath()), "plugin-host")
	p := filepath.Join(dir, name+"-"+hex.EncodeToString(sum[:6])+".js")
	if b, err := steady.ReadFile(p); err == nil && bytes.Equal(b, js) {
		return p, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := steady.WriteFile(p, js, 0o644); err != nil {
		// Another instance may have put the same script there and opened
		// it for Bun, so Windows won't let us rename ours over it.
		if b, readErr := steady.ReadThere(p); readErr != nil || !bytes.Equal(b, js) {
			return "", err
		}
	}
	return p, nil
}

func start(ctx context.Context) (*host, error) {
	bun, err := hostBun(ctx)
	if err != nil {
		return nil, err
	}
	h, crashed, err := startOn(ctx, bun)
	if crashed {
		err = whyDied(ctx, bun, err)
	}
	if err == nil || !crashed || os.Getenv("MAGPIE_BUN") != "" {
		// a Bun that can't be started at all isn't fallen back from: the
		// one before is the same build for this system, and setting this
		// one aside would mark a good version bad (#1877)
		return h, cantStart(bun, err)
	}
	// the Bun magpie last took died starting the host: the one before it,
	// and the new one set aside when that one starts it
	prev, ok := fallBack()
	if !ok {
		return nil, err
	}
	h, _, perr := startOn(ctx, prev)
	if perr != nil {
		return nil, err
	}
	setAside(filepath.Base(filepath.Dir(bun)), fmt.Sprintf("the plugin host died on it: %s", err))
	return h, nil
}

var (
	catalogSyncing  sync.WaitGroup
	catalogCancelMu sync.Mutex
	catalogCancels  = map[int]context.CancelFunc{}
	catalogCancelID int
	syncCatalog     = catalog.SyncIfMissing // a var for tests
)

func cancelCatalogSyncs() {
	catalogCancelMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(catalogCancels))
	for _, c := range catalogCancels {
		cancels = append(cancels, c)
	}
	catalogCancels = map[int]context.CancelFunc{}
	catalogCancelMu.Unlock()
	for _, c := range cancels {
		c()
	}
	catalogSyncing.Wait()
}

// startOn starts the host on the bun given; crashed is whether it died
// before it started.
func startOn(ctx context.Context, bun string) (*host, bool, error) {
	js, err := hostFile()
	if err != nil {
		return nil, false, err
	}
	pi, err := hostScript("pi", piJS)
	if err != nil {
		return nil, false, err
	}
	opens, err := hostScript("opens", opensJS)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(settings.Dir(), 0o700); err != nil {
		return nil, false, err
	}
	catalog.Seed() // the shipped copy, read until models.dev answers
	if catalog.Source() == "" {
		// a plugin's provider has the models models.dev lists for it, as in
		// OpenCode; sync in the background so starting the host never stalls
		// on models.dev (#1922, #1928).
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		catalogCancelMu.Lock()
		catalogCancelID++
		id := catalogCancelID
		catalogCancels[id] = cancel
		catalogCancelMu.Unlock()

		catalogSyncing.Add(1)
		go func() {
			defer catalogSyncing.Done()
			defer func() {
				catalogCancelMu.Lock()
				delete(catalogCancels, id)
				catalogCancelMu.Unlock()
				cancel()
			}()
			if err := syncCatalog(cctx); err == nil {
				forgetProviders()
			}
		}()
	}
	// what the host is about to load from, for noteFiles to rebase on
	seen, seenParts := seenStampParts()
	// the host outlives the request that started it
	proxy := hostProxy(env()) // what bunCommand gives it
	cmd := bunCommand(context.Background(), bun, settings.Dir(), "run", "--preload", opens, js)
	addr := hostAddr(cmd.Env)
	log.Printf("plugin: host starts with %s", netLine(cmd.Env))
	cmd.Env = hostEnv(cmd.Env)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, false, err
	}
	// stdout and stderr are read apart from Wait (proc.Output), so the
	// child is reaped when it ends, whatever holds a copy of them
	output, err := proc.NewOutput(cmd)
	if err != nil {
		return nil, false, err
	}
	// started and counted live under one lock, so EndHosts misses none
	live.Lock()
	if live.ended {
		live.Unlock()
		output.Close()
		return nil, false, errHostsEnded
	}
	// in a tree of its own: what its plugins start is ended with it
	tree, waited, err := output.StartTree(cmd)
	if err != nil {
		live.Unlock()
		return nil, false, err
	}
	if live.efficient {
		tree.SetEfficiencyMode(true)
	}
	hctx, hcancel := context.WithCancel(context.Background())
	h := &host{
		cmd: cmd, in: in,
		calls:    map[int64]*call{},
		dead:     make(chan struct{}),
		slots:    make(chan struct{}, callLimit()),
		streams:  make(chan struct{}, streamLimit()),
		out:      make(chan writeReq, callLimit()),
		ctrl:     map[int64]*ctrl{},
		ctrlWake: make(chan struct{}, 1),
		ctx:      hctx,
		cancel:   hcancel,
		proxy:    proxy,
		proxyAt:  time.Now(),
		started:  time.Now(),
		addr:     addr,
		output:   output,
		waited:   waited,
		tree:     tree,
	}
	live.hosts[h] = true
	live.Unlock()
	go func() {
		drainStderr(output.Err)
		output.ErrRead()
	}()

	forgetTags() // a tag is what the running plugin says, before it says any
	go h.read(output.Out)
	go h.reap()
	go h.writerLoop()
	go h.ctrlLoop()
	generation.Add(1)

	l := Load()
	type item struct {
		Spec    string         `json:"spec"`
		Target  string         `json:"target"`
		Options map[string]any `json:"options,omitempty"`
		Gateway string         `json:"gateway,omitempty"`
		// Path asks the host which of its files it loaded (Loaded.Files)
		Path bool `json:"path,omitempty"`
	}
	var items []item
	var held []Loaded
	for _, e := range l.Plugins {
		// a plugin that is only gateway middleware or an agent runs in
		// magpie (internal/plugin/middleware, internal/agentplug), not here
		if e.Off || InMagpieOnly(Target(e.Spec)) {
			continue
		}
		// one of the user's own whose files can't be read now (onPath)
		// would hold Bun's import of it, and every plugin with it: it is
		// left out until it can be read, which changes pathsStamp and
		// starts the host again
		if why := Held(Target(e.Spec)); why != "" {
			held = append(held, Loaded{Spec: e.Spec, Error: why})
			continue
		}
		items = append(items, item{e.Spec, Target(e.Spec), hostOptions(Target(e.Spec), e.Options), Gateway(Target(e.Spec)), IsPath(e.Spec)})
	}
	var res struct {
		Plugins []Loaded `json:"plugins"`
	}
	ictx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	catalogPath := catalog.Source()
	if catalogPath == "" {
		catalogPath = catalog.CachePath()
	}
	opts := settings.Load().PluginOptions
	err = h.call(ictx, "init", map[string]any{
		"authPath":      AuthPath(),
		"modelsDevPath": catalogPath,
		"piPath":        pi,
		"directory":     settings.Dir(),
		"config":        l.Config,
		"prefer":        l.Prefer,
		"options":       opts,
		"plugins":       items,
		"loadMillis":    pluginLoadWait.Milliseconds(),
		"listMillis":    pluginListWait.Milliseconds(),
		"lineMax":       h.lineLimit(),
		"heavy": map[string]any{
			"mb":          heavyBound(),
			"afterMillis": heavyAfter.Milliseconds(),
			"everyMillis": heavyEvery.Milliseconds(),
		},
	}, &res)
	if err != nil {
		crashed := !h.alive()
		h.stop()
		return nil, crashed, fmt.Errorf("starting plugins: %w", err)
	}
	res.Plugins = append(res.Plugins, held...)
	h.loaded = res.Plugins
	noteFiles(res.Plugins, seen, seenParts, h.started)
	noteLoaded(res.Plugins)
	noteHanded(opts)
	noteTools(res.Plugins)
	noteSearches(res.Plugins)
	for _, p := range res.Plugins {
		if p.Error != "" {
			log.Printf("plugin %s didn't load: %s", p.Spec, p.Error)
		}
	}
	return h, false, nil
}

// ServePages sets whether this magpie's host runs the services plugins'
// pages talk to (magpie.page.service), true until it is set. The app,
// magpie web, serve, tray and tui do; a command such as magpie plugin
// update doesn't, and its host may start while the app's host holds the
// service's port: a plugin that waits for its port then holds the
// command up, and goes on trying it in the background, to take it from
// the app's host when that restarts (#5187).
func ServePages(on bool) { noPageServices.Store(!on) }

var noPageServices atomic.Bool

// hostOptions are the options the host hands the plugin at target. In a
// magpie that runs no page services, a service the plugin's option
// moves is moved to a free port of its own, so the plugin's other parts
// load at once beside the app's host holding the real one. One no
// option moves is handed the plugin's options as they are.
func hostOptions(target string, options map[string]any) map[string]any {
	if !noPageServices.Load() {
		return options
	}
	w, _ := Window(target)
	if w == nil || w.Page == nil || w.Page.Service == nil || w.Page.Service.Option == "" {
		return options
	}
	port, err := freePort()
	if err != nil {
		return options
	}
	out := make(map[string]any, len(options)+1)
	maps.Copy(out, options)
	out[w.Page.Service.Option] = float64(port)
	return out
}

// freePort is a TCP port on 127.0.0.1 nothing listens on just now.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// pluginLoadWait bounds one plugin's load in the host, and
// pluginListWait one provider's model list in a listing: a plugin stuck on
// its vendor (a sign-in refused and tried again) is given up on by itself,
// within init's and refreshDeadline's own bounds, rather than holding up
// every plugin loaded or listed with it. Tests shorten them.
var (
	pluginLoadWait = 20 * time.Second
	pluginListWait = 20 * time.Second
)

// Plugins is how each plugin fared when the host loaded it, starting the
// host if need be.
func Plugins(ctx context.Context) ([]Loaded, error) {
	h, err := get(ctx)
	if err != nil {
		return nil, err
	}
	return h.loaded, nil
}
