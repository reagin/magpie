package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

func TestGatewayKeyNoQueueOverload(t *testing.T) {
	fresh(t)
	v, up := slowUp(t)
	if err := provider.Save(provider.Provider{ID: "slow", Name: "Slow", Key: "test-key", Models: []string{"m"}, Chat: up + "/v1"}); err != nil {
		t.Fatal(err)
	}
	keys, secrets := newCaller(t, "Team")
	key := keys[0]
	on := true
	if _, err := access.Update("concurrency-key", access.Change{Key: key.ID, MaxConcurrency: 1, NoQueue: &on}); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	gw := lanServer(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	call := func(ctx context.Context, path, tag string) laneReply {
		body := `{"model":"slow/m","stream":true,"max_tokens":8,"messages":[{"role":"user","content":"` + tag + `"}]}`
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, gw.URL+path, strings.NewReader(body))
		if err != nil {
			return laneReply{tag: tag, err: err}
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+secrets[0])
		resp, err := gw.Client().Do(r)
		if err != nil {
			return laneReply{tag: tag, err: err}
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return laneReply{tag: tag, status: resp.StatusCode, header: resp.Header, body: string(b), err: err}
	}
	const chat = "/v1/chat/completions"
	first := make(chan laneReply, 1)
	go func() { first <- call(ctx, chat, "a") }()
	within(t, "first request at vendor", func() bool {
		select {
		case r := <-first:
			t.Fatalf("first request finished before reaching the vendor: %+v", r)
		default:
		}
		return len(v.seen()) == 1
	})
	for _, tc := range []struct{ path, shape string }{
		{chat, `"error":{`},
		{"/v1/messages", `"type":"rate_limit_error"`},
		{"/api/chat", `"error":"`},
	} {
		busyCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		r := call(busyCtx, tc.path, "overload")
		stop()
		if r.err != nil || r.status != http.StatusTooManyRequests || r.header.Get("Retry-After") != "1" || !strings.Contains(r.body, tc.shape) || !strings.Contains(r.body, "queue none") || !strings.Contains(r.body, "Team") {
			t.Fatalf("over limit on %s: %+v", tc.path, r)
		}
	}
	if lane := s.KeyLanes()[key.ID]; lane.Busy != 1 || lane.Waiting != 0 {
		t.Fatalf("key lane: %+v", lane)
	}
	if got := v.seen(); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("vendor got %v", got)
	}
	close(v.gate("a"))
	select {
	case r := <-first:
		if r.err != nil || r.status != http.StatusOK || !strings.Contains(r.body, "[DONE]") {
			t.Fatalf("first request: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not finish")
	}
	within(t, "key slot released", func() bool { return len(s.KeyLanes()) == 0 })
	refused := 0
	for _, rec := range usage.Load(time.Time{}) {
		if rec.Rejected && rec.Status == http.StatusTooManyRequests && rec.ErrType == "gateway_key_concurrency" {
			refused++
		}
	}
	if refused != 3 {
		t.Fatalf("usage recorded %d concurrency refusals, want 3", refused)
	}
}

func TestGatewayKeyNoQueueIssuerReleasesPartialHold(t *testing.T) {
	fresh(t)
	s := serverOf(t)
	mux := &routeMux{ServeMux: http.NewServeMux()}
	mux.HandleFunc("POST /v1/embeddings", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := s.keySlots(mux, mux)
	on := true
	parentSecret, err := access.Update("add-key", access.Change{Name: "Parent", MaxConcurrency: 1, NoQueue: &on})
	if err != nil {
		t.Fatal(err)
	}
	parent, ok := access.Authenticate(parentSecret)
	if !ok {
		t.Fatal("unable to authenticate parent key")
	}
	if _, err := access.Update("issuer-key", access.Change{Key: parent.KeyID, Issues: true}); err != nil {
		t.Fatal(err)
	}
	issued, err := access.IssueKey(access.Issue{Name: "Child", TTL: time.Hour, Issuer: parent.KeyID})
	if err != nil {
		t.Fatal(err)
	}
	keyCap(t, issued.ID, 1)
	child, ok := access.Authenticate(issued.Key)
	if !ok || child.MaxConcurrency != 1 || child.Issuer == nil {
		t.Fatal("unable to authenticate capped child key")
	}
	release, _, err := s.keyLanes.take(context.Background(), keyLane(parent.KeyID), 1, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, stop := context.WithTimeout(access.WithIdentity(context.Background(), child), 2*time.Second)
	defer stop()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/embeddings", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "issued under") || !strings.Contains(w.Body.String(), "Parent") {
		t.Fatalf("issuer limit: %d %s", w.Code, w.Body.String())
	}
	if lanes := s.KeyLanes(); len(lanes) != 1 || lanes[parent.KeyID].Busy != 1 || lanes[parent.KeyID].Waiting != 0 {
		t.Fatalf("slots after issuer refusal: %+v", lanes)
	}
	limit := httptest.NewRecorder()
	s.keyLimit(limit, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/magpie/limit", nil))
	if !strings.Contains(limit.Body.String(), `"issuerNoQueue":true`) {
		t.Fatalf("missing issuer policy in key limit response: %s", limit.Body.String())
	}
	stop()
	canceled := httptest.NewRecorder()
	h.ServeHTTP(canceled, r)
	if canceled.Body.Len() != 0 || canceled.Header().Get("Retry-After") != "" {
		t.Fatalf("canceled request got an overload response: %d %s", canceled.Code, canceled.Body.String())
	}
}

func TestGatewayKeyMixedNoQueueKeepsStreamAlive(t *testing.T) {
	for _, issuerNoQueue := range []bool{false, true} {
		name := "child"
		if issuerNoQueue {
			name = "issuer"
		}
		t.Run(name, func(t *testing.T) {
			fresh(t)
			k, e := keepHeldAfter, watchEvery
			keepHeldAfter, watchEvery = 10*time.Millisecond, 5*time.Millisecond
			t.Cleanup(func() { keepHeldAfter, watchEvery = k, e })
			v, up := slowUp(t)
			if err := provider.Save(provider.Provider{ID: "slow", Name: "Slow", Key: "k", Models: []string{"m"}, Chat: up + "/v1"}); err != nil {
				t.Fatal(err)
			}
			s := serverOf(t)
			child := access.Identity{KeyID: "child", KeyName: "Child", MaxConcurrency: 1, NoQueue: !issuerNoQueue,
				Issuer: &access.Identity{KeyID: "parent", KeyName: "Parent", MaxConcurrency: 1, NoQueue: issuerNoQueue}}
			queueID, noQueueID := "parent", "child"
			if issuerNoQueue {
				queueID, noQueueID = noQueueID, queueID
			}
			acquire := func(id string) func() {
				t.Helper()
				rel, _, err := s.keyLanes.take(context.Background(), keyLane(id), 1, noLaneQueue, 0, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(rel)
				return rel
			}
			releaseQueue, releaseNoQueue := acquire(queueID), acquire(noQueueID)
			defer releaseQueue()
			defer releaseNoQueue()
			mux := &routeMux{ServeMux: http.NewServeMux()}
			mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				s.serve(w, r, provider.Chat, body)
			})
			h := s.keySlots(mux, mux)
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.ServeHTTP(w, r.WithContext(access.WithIdentity(r.Context(), child)))
			}))
			t.Cleanup(gw.Close)
			post := func(tag string) *http.Response {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				t.Cleanup(cancel)
				body := `{"model":"slow/m","stream":true,"messages":[{"role":"user","content":"` + tag + `"}]}`
				r, _ := http.NewRequestWithContext(ctx, http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(body))
				res, err := gw.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { res.Body.Close() })
				return res
			}
			if res := post("refused"); res.StatusCode != 429 || res.Header.Get("Retry-After") != "1" {
				t.Fatalf("full noQueue scope returned %d, Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
			}
			releaseNoQueue()
			res := post("waiting")
			if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "event-stream") || len(v.seen()) != 0 {
				t.Fatalf("queueable scope returned %d, %v, vendor requests %v", res.StatusCode, res.Header, v.seen())
			}
			if issuerNoQueue {
				acquire(noQueueID) // the issuer filled up while the stream waited for its child slot
			} else {
				close(v.gate("waiting"))
			}
			releaseQueue()
			body, err := io.ReadAll(res.Body)
			want := "[DONE]"
			if issuerNoQueue {
				want = `data: {"error":`
			}
			if err != nil || !strings.Contains(string(body), ": keepalive") || !strings.Contains(string(body), want) {
				t.Fatalf("waiting stream: %v %s", err, body)
			}
			if issuerNoQueue && (!strings.Contains(string(body), "queue none") || len(v.seen()) != 0) {
				t.Fatalf("issuer refusal: vendor got %v, stream %s", v.seen(), body)
			}
		})
	}
}

func TestProviderNoQueueTriesEligibleCandidates(t *testing.T) {
	fresh(t)
	v, up := slowUp(t)
	v2, up2 := slowUp(t)
	one, two := 1, 2
	p := provider.Provider{ID: "slow", Name: "Slow", Key: "k1", Keys: []provider.KeyAccount{{Key: "k2"}}, Models: []string{"m"}, Chat: up + "/v1", Anthropic: up,
		Routing: provider.Ordered, MaxConcurrency: &two, AccountConcurrency: map[string]int{provider.KeyID("k1"): 1, provider.KeyID("k2"): 1}, QueueLimit: 5, QueueWait: 60, NoQueue: true}
	other := provider.Provider{ID: "other", Name: "Other", Key: "k3", Models: []string{"m"}, Chat: up2 + "/v1", MaxConcurrency: &one, NoQueue: true}
	for _, p := range []provider.Provider{p, other} {
		if err := provider.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := provider.SaveGroup(provider.Group{ID: "pair", Name: "Pair", Members: []string{"slow/m", "other/m"}, Routing: provider.Ordered}); err != nil {
		t.Fatal(err)
	}
	g := newLaneRig(t)
	const chat = "/v1/chat/completions"
	g.send(g.ctx, chat, "slow/m", "a")
	within(t, "first request on k1", func() bool { return g.s.Lanes()["slow#"+provider.KeyID("k1")].Busy == 1 && len(v.seen()) == 1 })
	g.send(g.ctx, chat, "slow/m", "b")
	within(t, "second request on k2", func() bool { return g.s.Lanes()["slow#"+provider.KeyID("k2")].Busy == 1 && len(v.seen()) == 2 })
	refused := func(path, model, shape string) {
		t.Helper()
		g.send(g.ctx, path, model, "overload")
		r := g.reply()
		if r.err != nil || r.status != http.StatusTooManyRequests || r.header.Get("Retry-After") != "1" || !strings.Contains(r.body, shape) || !strings.Contains(r.body, "queue none") {
			t.Fatalf("over limit on %s for %s: %+v", path, model, r)
		}
	}
	refused(chat, "slow/m", `"error":{`)
	if got := v2.seen(); len(got) != 0 {
		t.Fatalf("unselected provider got %v", got)
	}
	g.send(g.ctx, chat, "group/pair", "c")
	within(t, "group advances to other", func() bool { return slices.Contains(v2.seen(), "c") })
	refused(chat, "group/pair", `"error":{`)
	refused("/v1/messages", "slow/m", `"type":"rate_limit_error"`)
	for _, lane := range g.s.Lanes() {
		if lane.Waiting != 0 {
			t.Fatalf("request queued: %+v", lane)
		}
	}
	if got := v.seen(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("first vendor got %v", got)
	}
	if got := v2.seen(); !slices.Equal(got, []string{"c"}) {
		t.Fatalf("second vendor got %v", got)
	}
	for _, x := range []struct {
		vendor *slowVendor
		tag    string
	}{{v, "a"}, {v, "b"}, {v2, "c"}} {
		close(x.vendor.gate(x.tag))
		if r := g.reply(); r.tag != x.tag || r.status != http.StatusOK || !strings.Contains(r.body, "[DONE]") {
			t.Fatalf("request %s: %+v", x.tag, r)
		}
	}
	within(t, "provider slots released", func() bool { return len(g.s.Lanes()) == 0 })
}

func TestProviderNoQueueSharesSlotsWithEmbeddings(t *testing.T) {
	fresh(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			t.Error("an embedding was sent while the provider key's slot was held")
		}
		io.WriteString(w, `{"data":[{"id":"text-embedding-3-small"}]}`)
	}))
	t.Cleanup(up.Close)
	limit := 1
	p := saveFetched(t, provider.Provider{ID: "relay", Name: "Relay", Chat: up.URL + "/v1", Key: "test-key", MaxConcurrency: &limit, NoQueue: true})
	s := serverOf(t)
	release, ok := s.lanes.acquire(t.Context(), candidateOf(p, "text-embedding-3-small").who(), limit)
	if !ok {
		t.Fatal("could not reserve the provider key's lane")
	}
	t.Cleanup(release)
	r := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"relay/text-embedding-3-small","input":"hello"}`))
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), "queue none") {
		t.Fatalf("embedding returned %d, Retry-After %q, %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	if rec := lastUsage(t); !rec.IsRejected() || rec.Status != http.StatusTooManyRequests || !strings.Contains(rec.Error, "queue none") {
		t.Fatalf("expected a recorded gateway refusal, got %+v", rec)
	}
}
