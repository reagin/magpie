package gateway

import (
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// serve routes one parsed-enough request to its provider.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, from provider.Protocol, body []byte) {
	rq := &serveTurn{s: s, w: w, r: r, from: from, body: body}
	rq.readRequest()
	defer func() {
		rq.unmask()
		rq.named()
	}()
	rq.askedModel()
	// the body as the agent wrote it is rarely the one read (requestModel,
	// spawnAgentModels and the Lite lift each write a new one), and its
	// turn, folder and git are read from it two or three times (affine,
	// dirOf, a pause by folder): held, one parse serves them all
	// (factsOf), where each read parsed the whole conversation again,
	// ~27 MB a time for a 4 MB Codex request (XiaoYin_OK on X)
	if rel := fastjson.HoldScoped(rq.plain, nil); rel != nil {
		defer rel()
	}
	rq.beginCall()
	defer func() { rq.capture.live.finish(rq.call.Status >= 400, rq.call.Usage.Output) }()
	// the log has the body as it went: masked, or as written where it
	// went so
	rq.logBody = func(b []byte) {
		rq.call.RequestBody, rq.call.RequestTruncated = s.keptRequestBody(b)
		if rq.wholeBodies {
			rq.call.wholeIn = b
		}
		if rq.call.wire != nil {
			rq.call.wire.body = b
		}
	}
	defer discardArchive(rq.capture)
	rq.r, rq.watched = observeRequest(rq.r, rq.call.Kind, rq.body)
	// what the request's tries send up to the vendor is summed in its
	// context, where forwardOnce and codexBackend add each try's bytes,
	// for the ledger row to read (#4456)
	rq.r = rq.r.WithContext(s.countBytes(rq.r.Context()))
	defer func() { rq.watched.end(rq.call, time.Since(rq.start).Milliseconds()) }()
	rq.recorders()
	rq.standIn()
	if rq.resolveModel() {
		return
	}
	if rq.findGroup() {
		return
	}
	if rq.sealedTaskLead() {
		return
	}
	rq.groupRules()
	if rq.mediaFit() {
		return
	}
	if rq.planCandidates() {
		return
	}
	if rq.noneLeft() {
		return
	}
	if rq.keepAffinity() {
		return
	}
	defer s.opened(rq.stuck)
	rq.ruleEffort()
	if rq.groupMedia() {
		return
	}
	rq.spreadLoad()
	defer rq.unburst()
	if rq.beginRoute() {
		return
	}
	// what masking swapped, recorded for Settings → Privacy, unless the
	// request went as written. The record names the provider and model
	// the last try went to, not the group's first member, which a
	// failover may never have reached
	noteChecked(rq.r, rq.sentWhole, rq.maskedHits)
	if !rq.sentWhole {
		m, done := noteMaskedUntil(rq.r, "chat", rq.maskedHits, sentOf(rq.maskedHits, rq.body), rq.tr.ID, rq.p.ID, rq.call.Model)
		if m != nil {
			s.trace.update(rq.tr, func(t *Route) { t.Masked = m })
		}
		defer func() { done(rq.call.Provider, rq.model) }()
	}
	rq.triesBegin()
	defer func() {
		if rq.handed.release != nil {
			rq.handed.release()
		}
	}()
	rq.groupPatience()
	if from == provider.Responses && (compactionTriggerIn(rq.body) || wire.UnaryCompact(rq.r)) {
		watch := &compactionWatch{w: rq.w}
		rq.w = watch
		defer func() {
			if rq.sealedBy != nil {
				if enc := watch.sealed(); enc != "" {
					wroteCheckpoint(enc, *rq.sealedBy)
				}
			}
		}()
	}
	// the plan as it stands for the tries: whether the one that answers
	// stood in for a member listed ahead of its own (standsInFor)
	rq.plannedCs, rq.plannedOrder = slices.Clone(rq.cands), rq.pl.order
	rq.walkBegan = time.Now() // the serial walk's start, for groupBudget (#5113)
	defer func() {
		if rq.nearDone != nil {
			rq.nearDone()
		}
	}()
	rq.capTakes()
	defer func() {
		if rq.onWay != nil {
			rq.onWay()
		}
	}()
	defer func() {
		if rq.convoLeave != nil {
			answered := rq.call.Status > 0 && rq.call.Status < 400
			rq.convoLeave(answered)
			if answered {
				s.acctSessions.movedFrom(rq.convo, rq.convoAt)
			}
		}
	}()
	rq.reviewSetup()
	defer func() {
		if rq.slowAsk != "" {
			letSlowAsk(rq.slowAsk)
		}
	}()
	defer func() {
		if rq.budgetLet != nil {
			rq.budgetLet()
		}
	}()
	for i := 0; i < len(rq.cands); i++ {
		y := &serveTry{s: s, from: from, rq: rq, i: i}
		end := y.run()
		i = y.i
		if end == stopTries {
			break
		}
	}
	rq.record()
}

// serveTry is one pass of serve's loop: the candidate it tries, and what
// each step of the try works out for the steps after it.
type serveTry struct {
	// from the loop around it
	s    *Server
	from provider.Protocol
	rq   *serveTurn
	i    int

	// set by admit
	c               candidate
	timedCandidates []candidate

	// set by capGate
	nearUsed, nearAhead float64
	near                bool

	// set by holdReply
	last       bool
	pass       bool
	firstToken int
	lastCut    bool
	hw         *holdWriter
	retell     int
	noRetell   bool

	// set by tryBody
	began       time.Time
	nt          netTrace // where the try's time went (TryNet)
	attemptBody []byte
	sightBody   []byte
	roomless    bool
	voidRoomed  bool

	// set by effortFor
	fixed string

	// the reasoning the rule that put this member first asks it for
	// (#2633), over the agent's, a suffix's and the turn's pick; a
	// member fixed at an effort keeps its own
	ruled string

	mappedFrom string
	picked     bool // the effort asked for in place of the agent's
	fast       bool
	ownFast    bool
	ultra      bool

	// an effort changed mid-thread goes as an update in the history,
	// which keeps the prompt the upstream cached (#617)
	updated bool

	// set by prepareSend
	at           *wire.SentAt
	autoPicked   func() []copilot.AutoPick
	entryOf      func() (string, string)
	restAfterTry func() Rest
	holdTimed    func(rested Rest, back time.Time)
	held         bool      // answered as its vendor did a moment ago, without asking
	heldBack     time.Time // when the first of those held out of their allowance is back

	// set by send
	heldRestricted bool // held as an account its vendor restricted (restrictedHeld)
	heldOver       bool // held as overloaded (overloadHeld)

	// when the request that last went out began to (GetConn), and
	// when its body was written
	asking, asked, wrote atomic.Int64

	queued         int64 // ms it waited for a slot of its key's or account's
	laneErr        error // turned away by its key's or account's queue
	spentBeforeTry bool
	earlyRest      Rest

	// set by settle
	outgrew    bool // a failure that didn't say so was the request's length
	reviewedAs string

	// set by noteTry
	try Try

	// set by retryShape
	overTry   bool
	overSpent bool

	// set by failover
	signInLost bool

	// set by failRest
	protected bool
}

// tryEnd is how a step of a try ends: going on with the try, on to the
// next candidate, or done with the request.
type tryEnd int

const (
	tryOn     tryEnd = iota // the try goes on to its next step
	nextTry                 // the next candidate is asked
	stopTries               // the request is done with its tries
)

// run tries the ith candidate and reports whether the next one is asked.
func (y *serveTry) run() tryEnd {
	if e := y.admit(); e != tryOn {
		return e
	}
	if e := y.capGate(); e != tryOn {
		return e
	}
	y.holdReply()
	if e := y.tryBody(); e != tryOn {
		return e
	}
	if e := y.effortFor(); e != tryOn {
		return e
	}
	y.prepareSend()
	if e := y.send(); e != tryOn {
		return e
	}
	if e := y.settle(); e != tryOn {
		return e
	}
	y.noteTry()
	if e := y.stalls(); e != tryOn {
		return e
	}
	if e := y.retryShape(); e != tryOn {
		return e
	}
	if e := y.failover(); e != tryOn {
		return e
	}
	if e := y.failRest(); e != tryOn {
		return e
	}
	if e := y.failLast(); e != tryOn {
		return e
	}
	if e := y.lastWords(); e != tryOn {
		return e
	}
	return y.answered()
}

// serveTurn is one request serve answers: what it was given, what each
// step of planning works out, and what its tries share.
type serveTurn struct {
	// what serve was given
	s    *Server
	w    http.ResponseWriter
	r    *http.Request
	from provider.Protocol
	body []byte

	// set by readRequest
	start     time.Time
	plain     []byte
	maskDone  bool
	sentWhole bool
	unmask    func()
	askedFor  string
	named     func()

	// set by askedModel
	wholeBodies bool
	asked       string
	askedEffort string

	// set by beginCall
	capture   *captureResponseWriter
	who       caller
	agent     string
	ruleAgent string
	metadata  sessionMetadata
	call      Call

	// set by serve
	logBody func(b []byte)
	watched *observed

	// set by recorders
	finishCapture func()
	logged        func()
	turnedAway    func()

	// set by standIn
	move func(to string, why string)

	// a stand-in below that puts the request on another model says so
	// on its route, and why (Route.Moved)
	moved *ModelMove

	desktopCheck   bool // Claude Desktop's check that the gateway answers
	passCaps       bool
	subagent       *codex.SubagentPick
	subagentEffort string
	subagentID     string

	// set by resolveModel
	p     provider.Provider
	model string

	// set by findGroup
	g          provider.Group
	ms         []provider.Member
	isGroup    bool
	maskedHits maskHits
	keyWho     access.Identity
	keyHeld    bool
	accHeld    bool
	chose      bool

	// a model a pause rule holds for now is out of the group: not first,
	// not a failover, not where the conversation was (John on Discord: a
	// model paused in its vendor's peak hours)
	paused []provider.Paused

	// set by sealedTaskLead
	sealedTask bool
	sealers    []string

	// set by groupRules

	// a classifier's own call to a group (a group's classifier may be one)
	// asks no classifier in turn: one that is, however far round, the group
	// asking would ask itself for ever
	//
	// Nor does Claude Desktop's check (desktopProbe): it is no user's turn,
	// and it has 10 seconds to be answered as Desktop starts (8 from Test
	// connection). Asked of a group with intent rules or Effort auto, its
	// "." waited on the classifier first, up to the Classifier timeout's 8
	// seconds, so the first check after a start was cancelled as a 499
	// and the second, its verdict kept or the classifier resting, passed
	// (CyberCaius on Discord, v0.1.1847). It goes by the group's order,
	// as a model's check does.
	ask classifier

	ruleAt, words string
	ruleReq       *Request // parsed for the rules of the group or a group in it
	hit           *RuleHit

	// set by mediaFit
	seeing func() (string, bool)

	// set by planCandidates
	scope     string
	mode      string
	rotate    bool
	spread    bool
	leadScope string

	// the primary, then its fallbacks while it can't take the request and
	// nothing has been sent yet
	cands []candidate

	pl        planned
	group     *GroupRef
	agentPick string

	// a compaction a provider set to compact natively sealed goes only to
	// the key or account that sealed it, or is refused saying so: never
	// to another, to be refused, dropped or summarised (#1099). Codex's
	// trigger goes only where it can be asked as Codex sent it.
	checkpoint *checkpointWriter

	accountHeld bool // every candidate was an account or key the calling key may not use

	// set by noneLeft

	// a Codex reset spent before any try, on an account held as it won't
	// spend its credits
	resetFirst *AutoReset

	// set by keepAffinity
	convID      func() string
	aff         *Affinity
	stuck       string
	strictAlone bool

	// and the others Strict left out, asked only when the vendor's safety
	// filter refuses what the conversation's own one was sent: a refusal
	// is about the request's content, not the account Strict keeps, and
	// that one refuses the same words every time it is asked (Winnie7572
	// on X: a member's 451 ended every try at it, five members ready)
	strictLeft []candidate

	// set by ruleEffort
	leadAccount string

	// the rules of the groups in the group, down the one that goes first
	nested []NestedRule

	nestedAt []string
	effort   string
	wanted   string

	// set by groupMedia

	// A vision rule may choose a vision model even when the group has
	// text-only fallbacks. A failure must not send a current user image to
	// one of them. Historical images and tool results are omitted per
	// candidate below, so a text-only fallback can still answer those.
	// With a model to describe them, a text-only member is given the images
	// described instead.
	// Described only when such a member is tried: a rule that sends the
	// images to a model that sees asks for no description.
	seenGroup func() ([]byte, error)

	pin string

	// set by spreadLoad
	small   []candidate
	smallW  []Weighed
	unburst func()

	// set by beginRoute
	all         []candidate
	restLeft    []candidate
	briefLeft   []candidate
	cacheReport *Request
	link        *TitleLink
	tierAsked   string
	tr          *Route

	// set by triesBegin
	promptRead      func() *Prompt
	roomFor         string
	roomCap         int
	providerKeyID   string
	providerKeyName string
	providerAccount string
	autoReset       bool
	creditsAsked    map[string]bool
	emptied         map[string]map[string]bool
	regionAsked     map[string]int
	unreachedAsked  map[string]int
	lastCutDone     bool
	freshNext       bool
	unservedBy      map[string]bool
	unlisted        []candidate
	unlistedW       []Weighed
	kept            *keptAlive
	streams         bool
	gaveWay         map[string]bool

	// set by groupPatience

	// a group's members that failed in a way that passes are asked again,
	// once each has been, for up to its Patience (#1418): a member of a
	// group in the group uses the innermost that sets Patience (#2410)
	patience, patienceFallback time.Duration

	reloops   int
	reasked   int
	overAsked map[string]int
	wantWhole bool

	// set by serve
	plannedCs    []candidate
	plannedOrder []Weighed
	walkBegan    time.Time

	// set by capTakes
	nearBehind       map[string]bool
	takeKeyBeforeCap func() error
	nearInKey        time.Duration // the key's slot waited for before an account's turn near its cap
	keyRefused       func(err error) bool

	// set by reviewSetup
	reviewer      string
	reviewKey     string
	reviewTurnN   int
	reviewOpen    string
	reviewAnswer  bool
	reviewStalled bool
	reviewReq     *Request

	// set by serve

	// the row of the try before, when it failed and handed the request
	// on, written once the next try begins
	failedRow func()

	// what a try of a provider with a budget holds of it (budgetTake),
	// let go once the try's call is in the usage log: as the next
	// candidate is asked, its row written, or as the request ends, after
	// its record
	budgetLet func()

	// the turn near its cap the try before took, given back as the next
	// begins or the request ends (cap_near.go)
	nearDone func()

	convoLeave func(kept bool)
	skipped    []string

	// the ask of a model resting after slow starts this request holds
	// (takeSlowAsk), given back as another candidate is asked or the
	// request ends
	slowAsk string

	// the slot a request waiting in a full lane took of the key or account
	// it went to instead (waitMate), for that one's try; given back if it
	// isn't the one tried next, or when serve ends with it unused
	handed struct {
		who     string
		release func()
		waited  time.Duration // how long it waited where it was, the first try's
	}

	// the conversation counted on the try's key or account, for its
	// provider's MaxSessions (session_cap.go): let go as the next try
	// begins, as one never answered there, and kept on the one that
	// answers as the request ends. Told only when a limit asks: it may
	// hash the conversation's opening
	convo, convoAt string

	// onWay takes back a turn counted out on its account from its
	// near-cap check (lanes.plan) once its lane counts it, or it leaves
	onWay func()

	lastTried provider.Provider // the last try's, for its model's context window and the usage's endpoint
	where     string            // the last try's provider.Where, for the usage

	// ended is when the last try's reply ended: the request's ms end there,
	// not after what magpie writes down of it once it has (#1939: sticks
	// and the provider's last answer, saved to disk, took seconds on a busy
	// disk, and the reply's speed counted them as its own)
	ended time.Time

	firstBegan time.Time // when the first try began

	// groupUnknown is whether the member the images are first described
	// for is counted text-only for knowing nothing of it (CallFor.Unknown)
	groupUnknown bool

	other            *Try   // the first failure that wasn't an allowance run out
	sent             string // the reasoning the last try's model was asked for
	clientResponseID string // only a reply released to the client owns this ID
	wentAt           string // and the level that went, once translated (wireEffort, #1636)
	wentTier         string // the service tier the last try went out at (noteWireTier, #1784)
	wentAs           string // the model id the last try went out under, when another than its model (wire.SentName)
	sentMs           int64  // ms from the request to its answering try going to the vendor

	// of it, magpie's own, the tries that failed first and the wait for a
	// slot (usage.Record.Own, Retried, Queued: #1532)
	ownMs, retriedMs, queuedMs int64

	repicked int    // times Copilot's Auto was asked again for a model the account is served
	resealed int    // what of the conversation another account sealed was taken out: what it sealed (1), then all reasoning (2), then its compaction (3)
	plainFor string // the account and model asked again without effort updates (#617)
	floored  bool   // the reply's length raised to what the provider takes

	// the account and model asked again for the room its model has after
	// its API's default cut a reply void (noteVoid), once a request
	voidFor string

	refusals int       // the tries the safety filter refused so
	busyNow  []busyTry // the members of this round that failed so

	// the conversation's own key or account, kept for what its vendor
	// cached, asked once more after a moment for a failure that passes
	// before it moves (keptAgain, jiabubu)
	keptAsked bool

	planAgain   int         // times a group's member was asked again in place for the Qwen Token Plan's concurrency 429 (qwenPlanBusy)
	again       int         // times the last one left has been tried again
	sameRefusal bool        // the last try's 5xx was a mate's word for word: the request's
	forbade     []forbidden // the plain 403s and 5xx rested so far (forbiddenAlike)

	// the try whose plugin ended the turn on its upstream's stream dying
	// mid-call (plugins#38), asked again where it stood (cutReasks, #2873)
	cuts int

	waitFrom time.Time // when every member had first failed so
	rounds   int       // the rounds they were asked again in
	resort   *Try      // the failure that had the members roomy left out asked after all

	// the compaction a provider set to compact natively seals, read on the
	// way to Codex, and who sealed it remembered once it has answered
	// (#1099)
	sealedBy *candidate
}
