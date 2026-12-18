package gateway

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/privacy/redact"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// Server is the gateway.
type Server struct {
	client *http.Client
	// videoHolds are the videos whose vendor asked to wait before their
	// status is asked again (video_busy.go)
	videoHolds videoHolds
	// ending closes once the gateway stops serving, for a stream with no
	// end of its own (routeEvents) to end before Shutdown, which would
	// wait its whole drain for it (streamsEnding)
	ending     chan struct{}
	endingOnce sync.Once
	endOnce    sync.Once

	// network is what this gateway has heard of the network (offline.go)
	network network

	// recall is the reasoning of replies with calls, for a client that
	// sends the calls back without it (reasoning_recall.go)
	recall reasoningRecall

	mu     sync.Mutex
	recent []Call
	calls  uint64 // the last Call.ID given
	// unfit remembers the endpoints each provider's models were turned away
	// from, so every later turn goes straight to one that takes them.
	unfit map[string]bool
	// unfitUntil is when a mark in unfit ends, for one a relay's "no
	// channel for now" made (markNoChannel); a mark with none is kept
	// while magpie runs
	unfitUntil map[string]time.Time
	// effortsTaken is the reasoning levels each provider's model was said
	// to take by a refusal of another (effort_clamp.go)
	effortsTaken map[string][]string
	// voidRooms is the reply limit each provider's model is asked for
	// when a request names none, once its API's own default cut a reply
	// that said nothing (voidRoom)
	voidRooms map[string]int
	// refusedThinking is the thinking blocks each provider and account
	// refused as signed for another conversation (thinking_bound.go)
	refusedThinking map[string]bool
	subscription    *subscriptionBridge
	sessionsSaved   chan struct{} // closed after the predecessor has persisted its Claude sessions
	// mediaStore is the jobs and files of magpie's own media tools
	// (media_mcp.go)
	mediaStore mcpserver.MediaStore
	// uploads are the router's upload URLs and their files (upload_mcp.go)
	uploads      uploadStore
	debug        bool
	trace        trace // what routing did with each request, for the Gateway view
	titlePrompts titlePrompts
	// compactFails are the summaries each Codex conversation failed to
	// get in a row, for a compaction that keeps failing to stop being
	// asked (backend/codex/compact_guard.go, #2274)
	compactFails codex.CompactFails
	// bodyCaps are the byte caps providers refused a request over
	// (body_cap.go)
	bodyCaps bodyCaps
	// imageCaps are the image caps a model refused a request over, by
	// provider id and model (image_cap.go)
	imageCaps bodyCaps
	// outputCaps are the reply limits providers said were the most they
	// take when they turned a larger one away (maxoutput.go)
	outputCaps outputCaps
	// codexTurns is the model each Codex last had a turn of its own
	// answered on, by caller (codexMemoryStandIn)
	codexTurns sync.Map
	// held is the most prompt tokens each provider's model answered
	// (heldOf), by provider id and model
	held sync.Map
	// cacheApart holds each provider's model seen counting its input
	// apart from its cache on the Anthropic wire (cache_in_input.go), by
	// provider id and model
	cacheApart sync.Map
	// codexLeads is the model each Codex conversation's own turns last
	// went on, for its side calls to follow (codexFollowTo)
	codexLeads codexLeads
	// t3Leads is the model each Claude Code session T3 Code runs last
	// asked for on a turn of its own, for its side calls to follow
	// (t3ThreadTo)
	t3Leads t3Leads
	// codexSpawns is the model each Codex subagent thread was spawned on,
	// which a resumed one goes back on (codexResumeTo)
	codexSpawns codex.Spawns
	// the listener
	lnMu sync.Mutex
	ln   net.Listener
	// front is Front's handler, built once; mounted is the admin page's,
	// served at mountAt (Mount)
	frontOnce sync.Once
	front     http.Handler
	mountAt   string
	mounted   http.Handler
	// draining and grace: the gateway was told to end and finish what it
	// has (Drain): GET / answers 503, and its end waits grace for the
	// requests in flight
	draining atomic.Bool
	grace    atomic.Int64
	// sockets are the Responses WebSockets being served (responses_ws.go)
	sockets clientSockets
	// realtimes are the Realtime API sessions being served (realtime.go)
	realtimes realtimeSessions
	// what it serves other computers TLS with, nil without (tls.go)
	tls *tlsServer
	// the images described for models that can't see them (vision.go);
	// completed inline descriptions also survive a restart (vision_cache.go)
	sightMu        sync.Mutex
	sights         map[string]*sight
	sightOrder     []string
	sightFile      string
	sightDiskLines int
	// inline descriptions that may still have to save, from their creation
	// until see has saved or given up; a shutdown lets the count reach zero
	sightSaveMu    sync.Mutex
	sightSaving    int
	sightSavesIdle chan struct{} // closed while none may save
	// blind are the models that turned an image away while this server
	// ran, by "<provider>/<model>" (refuseSight): kept for the run alone,
	// so a vendor that adds sight is asked again after a restart
	blind sync.Map
	// toolBlind are the models that turned away an image in a tool's
	// output while this server ran, by "<provider>/<model>"
	// (refuseToolImages): each is sent a tool's images in a user turn
	// after its output (tool_images.go), kept for the run as blind is
	toolBlind sync.Map
	// the requests out at each key or account with a MaxConcurrency, and
	// those waiting their turn (concurrency.go)
	lanes lanes
	// the requests in flight of each gateway key with a MaxConcurrency,
	// and those waiting their turn (key_slots.go)
	keyLanes lanes
	// the conversations active on each gateway key, and on each key or
	// account of a provider, with a MaxSessions (session_cap.go)
	keySessionSet, acctSessions sessionSet
	// each account's one turn at a time near its usage cap (cap_near.go)
	nearCap nearCaps
	// what a turn spends on each account, for nearCap (cap_near.go)
	turnSpend turnSpends
	// the requests each key or account with a MaxRPM sent in the last
	// minute, and those about to go (rpm.go)
	rpms          rpms
	requestLimits requestLimits
	// what a restart would cut short (portbusy.go)
	busyCounters
	// every request's bytes up and down, as they go (Traffic)
	traffic traffic
	// when Antigravity last turned away the system prompt it refuses
	// (UnixNano, 0 for never): while that is recent, a group skips it for
	// such a request when someone is left after it (antigravityForeseen)
	agTurnedAway atomic.Int64
	// thoughtMu keeps the count of each member's thinking replies that
	// went on to an answer in a row, by "<provider>/<model>", for a
	// vendor that may refuse after its thinking (holdsThinking, #4512,
	// #4166)
	thoughtMu    sync.Mutex
	thoughtClean map[string]int

	// overflowLearned remembers, per conversation and the provider's model
	// that refused it, how large the request was when the model answered it
	// too long (#3453: a rule sent every request of a conversation to a
	// member whose bridge refused it as too long; another member answered,
	// and the next request tried the first all over again — twice within one
	// turn). An overflow says nothing is wrong with the account — the
	// request was too long for the model — so nobody rests, and the memory
	// is the conversation's, not the member's: another conversation, or a
	// key or account of the model on it, goes to it as before. The next
	// request of the same conversation, grown or unchanged, is refused the
	// same way, the fallback each time spending the member's answer and the
	// agent's wait.
	overflowLearned struct {
		sync.Mutex
		m map[string]map[string]refusedLong // conversation → provider\x00model → what it refused
	}

	// refusedSeals remembers, per conversation and the key or account that
	// refused it, what another one sealed: its reasoning, and the sealed copy
	// output token replay keeps of each message, call and web search (#3887).
	// Codex hands every earlier turn's items back on each request, so once a
	// conversation has moved, what was sealed before it moved is left out of
	// its later requests there up front, rather than refused and asked again
	// each turn. What the one it moved to sealed itself still goes along, for
	// its cache and its train of thought, and so does what it sealed before,
	// when the conversation comes back to it (sealedWho).
	refusedSeals struct {
		sync.Mutex
		m map[string]sealsRefused // scope|conversation|who → what it refused
	}

	// sealedWho remembers who sealed each sealed item magpie has seen a
	// conversation carry: the key or account (candidate.vendor) whose reply
	// it came in. A conversation that moves comes back to an account with
	// that account's own seals in it beside another's, and only the other's
	// are what it refuses (@WestLinkin on X: Hermes on three ChatGPT
	// accounts in turn, its cache read from the opening alone each time a
	// conversation came back, as everything sealed was left out, the
	// account's own too). A carried seal is noted as its reply comes
	// (carryReasoning); a Responses client's, when the next request of the
	// conversation carries it, by who answered that conversation last
	// (attributeSeals). One not known is anybody's, so it goes when refused.
	sealedWho struct {
		sync.Mutex
		m map[[sha256.Size]byte]sealing
	}

	// levelled is what Jev said of each set of intents: whether they are
	// levels every message is at, and what each is for (jevLevelled). It
	// holds as long as the intents do.
	levelled struct {
		sync.Mutex
		m map[string]levelling
	}

	// remoteRefreshes is when another magpie last had each card read again
	// here: one refreshed by hand is read at most once in remoteRefreshGap,
	// however often it is asked, so the vendor sees no more than this
	// computer's own refresh button would make it.
	remoteRefreshes struct {
		sync.Mutex
		at map[string]time.Time
	}

	// codexResetsAsked are the Codex accounts a reset is being spent on now
	// (codexReset): a second ask while the first is out is refused, not
	// spent as well.
	codexResetsAsked struct {
		sync.Mutex
		m map[string]bool
	}

	classified struct {
		sync.Mutex
		m      map[string]classifiedAs
		failed map[string]classifyFailure // classifier model → its last failure
		// last: classifier model → why it couldn't say when last asked, an
		// answer that wasn't one among them; gone once it answers
		// (ClassifierFailure, #1929)
		last map[string]classifyFailure
		// group: routing group id → why its classifier couldn't say when that
		// group last asked it; gone once it answers that group
		// (GroupClassifierFailure)
		group    map[string]groupFailure
		inflight map[string]*classifyCall
	}

	routed struct {
		sync.Mutex
		used     map[string]tokenUse // candidate restKey → tokens it served
		failures map[string]int      // candidate restKey → failures since it last answered
		slow     map[string]slowRun  // candidate restID → its slow starts since it last answered (restSlow)
		// candidate restID → its overloads in a row since it last answered
		// (restOverload)
		overloads map[string]slowRun
		answered  map[string]time.Time // provider ID → when one of its candidates last answered (answeringLately)
	}

	turnRules struct {
		sync.Mutex
		m map[string]turnRule // group|conversation → what its turn's rule was
	}

	sticks struct {
		sync.Mutex
		m map[string]stick // scope|conversation → who answered it last
		// opening: scope|conversation → who a conversation that nobody has
		// answered yet was sent to, while its first request is out. In turn,
		// leastHeld counts them with those answered, so a burst of new
		// conversations spreads rather than all going to the one holding the
		// fewest a moment before (#1342)
		opening map[string]stick
		// forks: scope|historyID → the stick key of the conversation that
		// history was last sent under, for a fork to find it by (forkOf)
		forks map[string]string
		// the file as last read or written: another magpie's writes (the one
		// handing over to this one) are read again when a conversation is missed
		from string
		mod  time.Time
	}

	// sticksSaving keeps one write of the file at a time, the latest last.
	sticksSaving sync.Mutex

	// sticksFlush is the write noteSticks has waiting, for the file at path.
	sticksFlush struct {
		sync.Mutex
		pending bool
		path    string
	}
}

// New makes a gateway.
func New() *Server {
	clearUploads()
	redact.SetKeyPath(filepath.Join(settings.Dir(), "redact.key"))
	redact.SetSentPath(filepath.Join(settings.Dir(), "redact-sent"))
	s := &Server{
		// a request counted against a MaxRPM waits for room in its minute
		// first (rpm.go); the ChatGPT backend is spoken to over HTTP/1.1
		// (netproxy.HTTP1, which provider/codex_http1.go sets); a vendor's
		// redirect is followed to its own origin only, so its key goes
		// nowhere else (provider.KeepsCredentials)
		client:        &http.Client{Transport: rpmTransport{upstreamTransport()}, CheckRedirect: provider.KeepsCredentials},
		unfit:         make(map[string]bool),
		unfitUntil:    make(map[string]time.Time),
		voidRooms:     make(map[string]int),
		subscription:  newSubscriptionBridge(),
		sessionsSaved: make(chan struct{}),
		debug:         os.Getenv("MAGPIE_DEBUG") != "",
		sightFile:     sightsPath(),
	}
	s.sticks.m = map[string]stick{}
	s.sticks.opening = map[string]stick{}
	s.sticks.forks = map[string]string{}
	s.classified.m = map[string]classifiedAs{}
	s.classified.failed = map[string]classifyFailure{}
	s.classified.last = map[string]classifyFailure{}
	s.classified.group = map[string]groupFailure{}
	s.classified.inflight = map[string]*classifyCall{}
	s.routed.used = map[string]tokenUse{}
	s.routed.failures = map[string]int{}
	s.routed.slow = map[string]slowRun{}
	s.routed.overloads = map[string]slowRun{}
	s.routed.answered = map[string]time.Time{}
	s.turnRules.m = map[string]turnRule{}
	s.overflowLearned.m = map[string]map[string]refusedLong{}
	s.refusedSeals.m = map[string]sealsRefused{}
	s.sealedWho.m = map[[sha256.Size]byte]sealing{}
	s.levelled.m = map[string]levelling{}
	s.remoteRefreshes.at = map[string]time.Time{}
	s.codexResetsAsked.m = map[string]bool{}
	s.loadSights()
	return s
}

// WhileServing is work only the magpie serving the gateway does, begun
// once it is bound and holds the serving lock (serving.go), and ended with
// it: one of the magpies on a config folder, never two at once, two
// Kubernetes pods on one volume included.
var WhileServing []func(context.Context)

// ListenAndServe runs the gateway until ctx ends, and returns once the
// requests in flight then have finished: within 2s, or, handing over, as
// long as a stream takes. A bind error means another magpie is already
// serving, which is fine for the caller to ignore.
func (s *Server) ListenAndServe(ctx context.Context) error {
	migrateLANKeyBestEffort()
	cfg, err := serverTLS()
	if err != nil {
		return err
	}
	s.lnMu.Lock()
	s.tls = cfg
	s.lnMu.Unlock()
	ln, err := s.listen(listenAddr())
	if err != nil {
		// say who has it, when that can be read, or that Windows keeps
		// it (portbusy.go)
		if b, ok := listenHeld(err); ok {
			return fmt.Errorf("%w (%s)", err, b.Sentence())
		}
		return err
	}
	ClearHeld()
	reservedPort.Store("")
	s.lnMu.Lock()
	s.ln = ln
	s.lnMu.Unlock()
	recordListening(ln.Addr())
	defer forgetListening()
	// the keys out of credit a magpie before this one rested go on
	// resting, and climb on from their rung (rest_store.go)
	loadRests()
	// and the rate limits and quotas still shown on their rows
	// (limit_notice.go)
	loadNotices()
	// the usage observers registered (usage.Observer) run while this
	// process serves
	stopObservers := usage.ServeObservers()
	defer stopObservers()
	// what it starts beside the server ends before it returns (loops.go)
	var bg loops
	freshCtx, stopFresh := context.WithCancel(ctx)
	defer stopFresh()
	// what another process writes to them is seen at once, not on the
	// loops' next look (#3185)
	bg.Go("filememo.Watch", func() {
		filememo.Watch(freshCtx, settings.Path(), provider.Path(), plugin.ListPath(), plugin.ToolsPath(), access.Path())
	})
	// and the OpenCode plugins another magpie turned on or off, added,
	// removed or updated (magpie plugin … in a terminal) are this one's at
	// once, as the window's change is, not on the next request
	bg.Go("plugin.KeepNoticing", func() { plugin.KeepNoticing(freshCtx, filememo.OthersEvery) })
	// and an edit of providers.json made by hand reaches the agents' own
	// model lists, as a save in the window does (sarosaka1023 on X)
	bg.Go("provider.FollowEdits", provider.FollowEdits(freshCtx, filememo.OthersEvery))
	// and the MCP hub's servers that the Library no longer gives are ended
	// It reads MCPHub, which a test swaps, so the gateway's end waits for
	// it: once ListenAndServe has returned, nothing it started still looks.
	pruned := make(chan struct{})
	go func() { defer close(pruned); mcpserver.KeepHubPruned(freshCtx) }()
	defer func() { stopFresh(); <-pruned }()
	srv := &http.Server{Handler: s.closesWhileDraining(s.Front()), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 5 * time.Minute}
	// what the magpie serving the gateway does, and only it: at once, or
	// once another magpie on this config folder lets go of it (serving.go:
	// a Kubernetes rolling update's old pod, draining)
	releaseServing := holdServing(ctx, servingLockPath(), func() {
		// the magpie serving the gateway, and only it, keeps the saved accounts
		// signed in, so two never refresh one sign-in at once
		bg.Go("provider.KeepLoginsAlive", func() { provider.KeepLoginsAlive(ctx) })
		// and tells the request hooks of an account to sign in again
		bg.Go("keepHooksToldOfSignIns", func() { keepHooksToldOfSignIns(ctx) })
		// and signs Codex and Claude Code in to their next account when the
		// one they are on is spent
		bg.Go("provider.KeepOnAnAccountWithRoom", func() { provider.KeepOnAnAccountWithRoom(ctx) })
		// and, when settings say to, starts its accounts' next windows as the last reset
		bg.Go("provider.KeepCodexWindowsWarm", func() { provider.KeepCodexWindowsWarm(ctx) })
		bg.Go("provider.KeepClaudeWindowsWarm", func() { provider.KeepClaudeWindowsWarm(ctx, warmClaude) })
		// and signs agy in to its next account when the one it is on runs
		// low, when the user turned that on (#1908)
		bg.Go("provider.KeepAgyOnAnAccountWithRoom", func() { provider.KeepAgyOnAnAccountWithRoom(ctx) })
		// and spends a Codex reset about to run out unused, for the accounts
		// that let it
		bg.Go("provider.KeepResetsFromRunningOut", func() { provider.KeepResetsFromRunningOut(ctx) })
		// and checks the WorkBuddy accounts in for the day's credits
		bg.Go("provider.KeepWorkBuddyCheckedIn", func() { provider.KeepWorkBuddyCheckedIn(ctx) })
		// and the Trae CN accounts (#694), and the MiniMax Code ones (#811)
		bg.Go("provider.KeepTraeCheckedIn", func() { provider.KeepTraeCheckedIn(ctx) })
		bg.Go("provider.KeepMiniMaxCheckedIn", func() { provider.KeepMiniMaxCheckedIn(ctx) })
		// and the Qoder ones' daily credits
		bg.Go("provider.KeepQoderCheckedIn", func() { provider.KeepQoderCheckedIn(ctx) })
		// and the accounts of the plugins that check in themselves
		bg.Go("provider.KeepPluginsCheckedIn", func() { provider.KeepPluginsCheckedIn(ctx) })
		// and the relays' accounts whose daily check-in the user turned on
		bg.Go("provider.KeepRelaysCheckedIn", func() { provider.KeepRelaysCheckedIn(ctx) })
		// and counts the calls those plugins' accounts made outside magpie
		// (Cursor's editor and cursor-agent) on the Usage page
		bg.Go("usage.KeepOutsideCallsRead", func() { usage.KeepOutsideCallsRead(ctx) })
		// and moves the built-in subscriptions being retired onto their plugins
		bg.Go("provider.KeepRetiringMoved", func() { provider.KeepRetiringMoved(ctx) })
		// and makes a signed-in plugin's search API the web search's while
		// none was ever set up (#7632)
		bg.Go("provider.KeepSearchAdopted", func() { provider.KeepSearchAdopted(ctx) })
		// and looks up which region the Claude accounts' way out to the
		// internet is in, through each of their proxies (internal/gateway/egress)
		bg.Go("egress.Keep", func() { egress.Keep(ctx, provider.ClaudeProxies) })
		bg.Go("provider.KeepPluginsListed", func() { provider.KeepPluginsListed(ctx) }) // models a plugin's vendor drops or adds, while magpie runs
		bg.Go("provider.KeepNewListed", func() { provider.KeepNewListed(ctx) })         // accounts signed in after the gateway started
		// and renews the plugins' sign-ins as they come due, used or not (#5080)
		bg.Go("provider.KeepPluginsSignedIn", func() { provider.KeepPluginsSignedIn(ctx) })
		// and those a signed-in account's vendor adds (a ChatGPT plan's new GPT)
		bg.Go("provider.KeepAccountsListed", func() { provider.KeepAccountsListed(ctx) })
		// and fetches the lists of the providers the user asked to keep fresh (#2135)
		bg.Go("provider.KeepListsFresh", func() { provider.KeepListsFresh(ctx) })
		// and follows a Remote magpie's list as it changes there (KaCli)
		bg.Go("provider.KeepRemoteListsFollowed", func() { provider.KeepRemoteListsFollowed(ctx) })
		// and reads the group rate of each key of a relay given a top-up rate (@YIXIE233 on X)
		bg.Go("provider.KeepKeyRatesRead", func() { provider.KeepKeyRatesRead(ctx) })
		// and keeps the community's plugins up to date, noting others' updates, and the Bun they run on
		bg.Go("plugin.KeepUpdated", func() { plugin.KeepUpdated(ctx) })
		bg.Go("plugin.KeepBunUpdated", func() { plugin.KeepBunUpdated(ctx) })
		for _, f := range WhileServing {
			bg.Go(loopName(f), func() { f(ctx) })
		}
	})
	defer releaseServing()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		// the work only it does ended with ctx: the next magpie takes it
		releaseServing()
		s.endStreams()
		c, cancel := context.WithTimeout(context.Background(), s.drainFor())
		defer cancel()
		// a socket's connection was taken from the server (hijacked), so
		// Shutdown doesn't wait for it: each ends after its turn in flight
		sockets := make(chan struct{})
		// a realtime session has no turn to wait for: it is closed going
		// away, and its client opens a new one
		s.realtimes.end()
		go func() { defer close(sockets); s.sockets.drain(c); s.realtimes.wait(c) }()
		s.shutdownServer(srv, c)
		<-sockets
		// An inline description may still have to save after its request
		// ended, or was canceled: wait for every such description to save or
		// give up, rather than have the next start describe the images again.
		if !s.waitSightSaves(c) {
			log.Printf("gateway: ending before image descriptions could all be saved; the next start may describe them again")
		}
		s.subscription.abortAll()
		close(s.sessionsSaved)
		provider.FlushServed() // what answered last, kept for the next start and the CLI
		s.flushSticks()        // who answered which conversation, for the next start or the magpie handed over to
		redact.FlushSent()     // how each text sent was masked, so the next start sends it the same
		// the MCP servers the hub started end with the gateway
		mcpserver.StopHub()
	}()
	err = srv.Serve(ln)
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		<-drained
		// ctx has ended, and with it every loop started beside the
		// server: none writes into the config folder once this returns
		bg.end()
		return nil
	}
	return err
}

// shutdownServer ends srv's serving: the requests in flight are given
// the drain to finish, and the ones still answering when the drain is
// over are cut.
//
// A listener closed before the shutdown is not a cut request. On Windows
// serveWSL closes the listeners it opened on the WSL networks when the
// gateway's context ends, and the shutdown closes them again: its second
// close says the network connection is closed, and the drain reads that
// as a timeout and says the requests in flight were cut — every Windows
// quit said so, with no request in flight (#7729).
func (s *Server) shutdownServer(srv *http.Server, c context.Context) {
	err := srv.Shutdown(c)
	if err == nil || errors.Is(err, net.ErrClosed) {
		return
	}
	// the requests still answering are cut where they are, and
	// an agent streaming one reads a reply broken off (Codex:
	// "error decoding response body")
	log.Printf("gateway: ending after %s with requests still in flight; they are cut (%v)", s.drainFor(), err)
	// Shutdown leaves them answering: closing their connections
	// cancels each one's context, so its upstream call ends too
	// and holds nothing (provider.Hold) past the gateway's end in
	// a process that goes on (a restart, a test)
	srv.Close()
}

// Handler routes the client APIs.
func (s *Server) Handler() http.Handler {
	mux := s.routes()
	// the goroutine dump first, ahead of every lock the rest can be stuck
	// on (dumpFirst)
	// a socket's turns go through all of it again (wire.SocketEntry); the
	// agent's Retry-After is bounded on the way out (retryCapped); a
	// caller the gateway is shared with isn't told how it was routed
	// (routingUntold)
	return wire.SocketEntry(s.dumpFirst(retryCapped(s.counted(headerLogged(holdCatalog(corsGuard(callerGuard(routingUntold(readOnlyGuard(mux, keySurfaceGuard(mux, withCaller(keptBodyRequests(keyLimited(remoteHeld(agentHeld(s.keySessions(mux, s.keySlots(mux, mux))))))))))))))))))
}

// routes are the client APIs, each by its pattern: readOnlyGuard reads
// which one a request is for, and TestReadOnlyKeyEveryRoute that each is
// judged for a read-only key.
func (s *Server) routes() *routeMux {
	mux := &routeMux{ServeMux: http.NewServeMux()}
	mux.HandleFunc("GET /{$}", s.info)
	// an OpenAI-compatible base URL answers too: Empryo lists a provider with
	// no key of its own only when its baseURL does
	mux.HandleFunc("GET /v1", s.info)
	mux.HandleFunc("GET /v1/{$}", s.info)
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("GET /models", s.models)
	mux.HandleFunc("GET /v1/models/{id...}", s.model)
	mux.HandleFunc("GET /muse-code/models", s.museModels)
	// Claude Desktop's third-party gateway looks for one here before it
	// takes the address
	mux.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"name": "magpie", "version": Version})
	})
	// the Ollama API's model routes, for a client that takes a custom
	// endpoint only as an Ollama server (ollama.go)
	mux.HandleFunc("GET /api/version", s.ollamaVersion)
	mux.HandleFunc("GET /api/tags", s.ollamaTags)
	mux.HandleFunc("POST /api/show", s.ollamaShow)
	// and its chat routes, for a client that chats only through them
	// (Zed's Ollama provider; ollama_chat.go)
	mux.HandleFunc("POST /api/chat", s.ollamaChat(false))
	mux.HandleFunc("POST /api/generate", s.ollamaChat(true))
	mux.HandleFunc("GET /v1/magpie/quotas", s.quotas)
	mux.HandleFunc("GET "+AccountsPath, s.accountsList)
	mux.HandleFunc("GET /v1/magpie/usage", s.usageSummary)
	mux.HandleFunc("GET /v1/magpie/usage/requests", s.usageRequests)
	mux.HandleFunc("POST /v1/magpie/usage/requests", s.usageIngest)
	mux.HandleFunc("GET /v1/magpie/quotas/history", s.quotasHistory)
	mux.HandleFunc("GET "+provider.RemoteCardsPath, s.quotaCards)
	mux.HandleFunc("POST "+provider.RemoteRefreshPath, s.quotaCardsRefresh)
	mux.HandleFunc("POST "+provider.RemoteCodexResetPath, s.codexReset)
	mux.HandleFunc("GET /v1/magpie/route", s.sessionRoute)
	mux.HandleFunc("GET "+StatuslinePath, s.statusline)
	mux.HandleFunc("POST "+StatuslinePath, s.statusline)
	mux.HandleFunc("GET /v1/magpie/trace", s.gatewayTrace)
	// a rest lifted from a magpie here that doesn't serve the gateway
	// (unrest_owner.go)
	mux.HandleFunc("POST "+UnrestPath, s.unrestAsked)
	mux.HandleFunc("GET "+routeSnapshotPath, s.routeSnapshot)
	mux.HandleFunc("GET "+routeEventsPath, s.routeEvents)
	mux.HandleFunc("GET /v1/magpie/concurrency", s.concurrency)
	mux.HandleFunc("GET /v1/magpie/limit", s.keyLimit)
	// the management API, for a key that may manage magpie (admin.go)
	mux.HandleFunc(AdminPath, s.admin)
	mux.HandleFunc("GET "+mcpserver.OwnPath, s.ownMCPList)
	// short-lived keys, issued by a key let issue them or from loopback
	// (issue_keys.go)
	mux.HandleFunc("POST "+KeysPath, s.issueKey)
	mux.HandleFunc("GET "+KeysPath, s.issuedKeys)
	mux.HandleFunc("DELETE "+KeysPath+"/{id}", s.revokeIssuedKey)
	// and one traded for an OIDC token, by a rule the user wrote
	// (oidc_keys.go)
	mux.HandleFunc("POST "+OIDCKeysPath, s.oidcIssueKey)
	// a magpie's proof that it holds a gateway key, asked with no key by
	// another magpie looking for it at a new address (remote_prove.go)
	mux.HandleFunc("POST "+provider.RemoteProvePath, s.prove)
	// magpie's CA, for mutual TLS (mtls.go)
	mux.HandleFunc("GET "+CAPath, s.caFile)
	// the Claude Code processes the Claude subscription runs, for magpie
	// claude-code runs (loopback only)
	mux.HandleFunc("GET "+claude.RunsPath, s.claudeRuns)
	// a heap profile of this process, for magpie heap (loopback only)
	mux.HandleFunc("GET "+HeapPath, s.heapProfile)
	// a CPU profile of this process over some seconds, for magpie cpu
	// (loopback only)
	mux.HandleFunc("GET "+CPUPath, s.cpuProfile)
	// every goroutine's stack and wait, for magpie goroutines (loopback
	// only)
	mux.HandleFunc("GET "+GoroutinesPath, s.goroutineDump)
	mux.HandleFunc("POST /v1/chat/completions", s.handle(provider.Chat))
	mux.HandleFunc("POST /chat/completions", s.handle(provider.Chat))
	mux.HandleFunc("POST /v1/responses", s.handle(provider.Responses))
	mux.HandleFunc("POST /responses", s.handle(provider.Responses))
	mux.HandleFunc("POST /v1/responses/compact", s.responsesCompact)
	mux.HandleFunc("POST /responses/compact", s.responsesCompact)
	mux.HandleFunc("GET /v1/responses", s.responsesOverHTTP)
	mux.HandleFunc("GET /responses", s.responsesOverHTTP)
	mux.HandleFunc("POST /v1/messages", claude.KeepsSignIn(s.handle(provider.Anthropic)))
	mux.HandleFunc("POST /messages", claude.KeepsSignIn(s.handle(provider.Anthropic)))
	mux.HandleFunc("POST /v1/systemone", s.serveSystemOne)
	// Codex's web.run tool (anton on Discord)
	mux.HandleFunc("POST /v1"+codex.AlphaSearchPath, s.alphaSearch)
	mux.HandleFunc("POST "+codex.AlphaSearchPath, s.alphaSearch)
	mux.HandleFunc("POST /v1/messages/count_tokens", claude.KeepsSignIn(s.countTokens))
	mux.HandleFunc("POST /v1/images/generations", s.images(false))
	mux.HandleFunc("POST /images/generations", s.images(false))
	mux.HandleFunc("POST /v1/images/edits", s.images(true))
	mux.HandleFunc("POST /images/edits", s.images(true))
	mux.HandleFunc("POST /v1/embeddings", s.retrieve("/embeddings", "embeddings"))
	mux.HandleFunc("POST /embeddings", s.retrieve("/embeddings", "embeddings"))
	mux.HandleFunc("POST /v1/rerank", s.retrieve("/rerank", "rerank"))
	mux.HandleFunc("POST /rerank", s.retrieve("/rerank", "rerank"))
	// OpenAI's Decisions API, typed answers to questions on one input
	mux.HandleFunc("POST /v1/decisions", s.decide)
	mux.HandleFunc("POST /decisions", s.decide)
	// speech to text, for a client's voice input (#2053)
	mux.HandleFunc("POST /v1/audio/transcriptions", s.transcribe("/audio/transcriptions", "transcriptions"))
	mux.HandleFunc("POST /audio/transcriptions", s.transcribe("/audio/transcriptions", "transcriptions"))
	mux.HandleFunc("GET /v1/realtime", s.realtime)
	mux.HandleFunc("GET /realtime", s.realtime)
	mux.HandleFunc("POST /v1/audio/translations", s.transcribe("/audio/translations", "translations"))
	mux.HandleFunc("POST /audio/translations", s.transcribe("/audio/translations", "translations"))
	mux.HandleFunc("POST /v1/audio/speech", s.speak)
	mux.HandleFunc("POST /audio/speech", s.speak)
	mux.HandleFunc("POST /v1/videos", s.videosCreate)
	mux.HandleFunc("POST /videos", s.videosCreate)
	mux.HandleFunc("GET /v1/videos/{id}", s.videosGet)
	mux.HandleFunc("GET /videos/{id}", s.videosGet)
	mux.HandleFunc("GET /v1/videos/{id}/content", s.videosContent)
	mux.HandleFunc("GET /videos/{id}/content", s.videosContent)
	// a provider's own API, as it is, at its host (native.go)
	for _, m := range nativeMethods {
		mux.HandleFunc(m+" "+NativePath+"{provider}/{path...}", s.native)
	}
	mux.HandleFunc("POST "+claude.MCPPath+"{token}", s.subscription.mcpCall)
	mux.HandleFunc("/mcp/{name}", s.mcpProxy)
	mux.HandleFunc(mcpserver.SearchPath, s.searchMCP)
	mux.HandleFunc(mcpserver.VisionPath, s.visionMCP)
	mux.HandleFunc(mcpserver.SpeechPath, s.speechMCP)
	mux.HandleFunc(mcpserver.ImagePath, s.imageMCP)
	mux.HandleFunc(mcpserver.FilesPath+"{name}", s.mediaServeFile)
	mux.HandleFunc(mcpserver.UploadPath+"{id}", s.uploadMCPFile)
	mux.HandleFunc(mcpserver.ToolsPath, s.toolsMCP)
	mux.HandleFunc(mcpserver.ToolsOne+"{plugin}", s.toolsMCPOne)
	mux.HandleFunc(mcpserver.HubPath+"{agent}", s.hubMCP)
	mux.HandleFunc(mcpserver.HubAll, s.hubMCP)
	mux.HandleFunc(codex.Path+"/", s.codexBackend)
	mux.HandleFunc("GET "+codex.CatalogPath, s.codexCatalog)
	mux.HandleFunc("GET /v1beta/models", s.geminiModels)
	mux.HandleFunc("POST /v1beta/models/{call...}", s.gemini)
	mux.HandleFunc("POST "+interactionsPath, s.interactions)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, provider.Chat, http.StatusNotFound, "magpie serves /v1/chat/completions, /v1/responses, /v1/messages, /v1/systemone, /v1/images/generations, /v1/images/edits, /v1/videos, /v1/embeddings, /v1/rerank, /v1/decisions, /v1/audio/transcriptions, /v1/audio/translations, /v1/audio/speech, /v1/realtime (WebSocket), /v1beta/models/* and /v1beta/interactions")
	})
	return mux
}

// responsesOverHTTP answers a GET on /v1/responses. A WebSocket upgrade
// is Responses over a WebSocket (#1005, #4058), each turn served as its
// POST is (responses_ws.go). A plain GET is told to POST.
func (s *Server) responsesOverHTTP(w http.ResponseWriter, r *http.Request) {
	if wire.WantsSocket(r) && s.serveResponsesSocket(w, r) {
		return
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeError(w, provider.Responses, http.StatusUpgradeRequired, "magpie relays Responses over HTTP only: send POST /v1/responses (streamed as SSE); Responses over a WebSocket is not served")
		return
	}
	w.Header().Set("Allow", "POST")
	writeError(w, provider.Responses, http.StatusMethodNotAllowed, "POST /v1/responses")
}
