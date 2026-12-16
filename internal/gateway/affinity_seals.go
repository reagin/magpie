package gateway

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// foreignReasoning is how a vendor refuses reasoning another account (or
// organization, or vendor) sealed: OpenAI's "The encrypted content for
// item rs_… could not be verified", invalid_encrypted_content, and for a
// web search another ChatGPT account ran "Encrypted content could not be
// decrypted or parsed." (#3887); xAI's
// (Grok's API and a SuperGrok account alike) "Could not decrypt the
// provided encrypted_content. Ensure the value is the unmodified
// encrypted_content from a previous response."; Azure's (through a relay
// in front of a deployment, snowshadow) "invalid encrypted summary",
// which names no item and spells it with spaces; xAI's compaction-blob
// refusal, as a key relay that proxies Grok hands it back for the
// reasoning item Codex writes with "content": null beside its
// encrypted_content (zminds #4412) — "Could not decode the compaction
// blob", which names no item and says nothing of encrypted content,
// where the #3392 shaping (xaiBody's) never runs because the relay's
// host isn't api.x.ai. Azure's next resource also says an item was created
// under a different Azure OpenAI resource; masking may replace Azure with ***.
var foreignReasoning = lazyre.New(`(?i)invalid_encrypted_content|invalid[ _]encrypted[ _](summary|content)|encrypted[ _]content.{0,80}could not be (verified|decrypted)|could not (decrypt|verify).{0,40}encrypted[ _]content|could not (decode|decrypt).{0,20}compaction[ _]blob|requested[ _]item.{0,80}created[ _]under[ _]a[ _]different[ _](azure|\*\*\*)[ _]openai[ _]resource`)

// refusedSeals remembers, per conversation and the key or account that
// refused it, what another one sealed: its reasoning, and the sealed copy
// output token replay keeps of each message, call and web search (#3887).
// Codex hands every earlier turn's items back on each request, so once a
// conversation has moved, what was sealed before it moved is left out of
// its later requests there up front, rather than refused and asked again
// each turn. What the one it moved to sealed itself still goes along, for
// its cache and its train of thought, and so does what it sealed before,
// when the conversation comes back to it (sealedWho).
var refusedSeals = struct {
	sync.Mutex
	m map[string]sealsRefused // scope|conversation|who → what it refused
}{m: map[string]sealsRefused{}}

type sealsRefused struct {
	at    time.Time
	seals map[[sha256.Size]byte]bool
}

// sealedItem is what's read of an input item to tell what it has sealed.
type sealedItem struct {
	Type    string          `json:"type"`
	Enc     string          `json:"encrypted_content"`
	Content json.RawMessage `json:"content"`
}

// sealedKinds are the input items a vendor seals for itself: its
// reasoning, and the compaction a conversation's earlier turns were
// folded into (OpenAI's, when Codex compacts on its own models; magpie's
// own is text by the time a request is sent). Refused, they go whole;
// any other item loses its sealed copy alone (withoutItemSeal).
var sealedKinds = map[string]bool{"reasoning": true, "compaction": true, "compaction_summary": true, "context_compaction": true}

var compactionKinds = []string{"compaction", "compaction_summary"}

// sealedCompactionKinds are the compactions Codex keeps a seal on
// (codex.KeepsSeal), what withoutRefusedCompaction takes out.
var sealedCompactionKinds = append(slices.Clone(compactionKinds), "context_compaction")

// seals are what is sealed (encrypted_content) in a Responses request's
// input, item by item (including sealed parts inside agent_message items).
func seals(body []byte) [][sha256.Size]byte {
	var q struct {
		Input []sealedItem `json:"input"`
	}
	if fastjson.Decode(body, &q) != nil {
		return nil
	}
	var out [][sha256.Size]byte
	for _, it := range q.Input {
		if it.Enc != "" {
			out = append(out, sha256.Sum256([]byte(it.Enc)))
		}
		if it.Type == "agent_message" {
			for _, content := range fastjson.ElementsOf(fastjson.Trim(it.Content)) {
				var part struct {
					Type             string `json:"type"`
					EncryptedContent string `json:"encrypted_content"`
				}
				if fastjson.Decode(content, &part) == nil && part.Type == "encrypted_content" && part.EncryptedContent != "" {
					out = append(out, sha256.Sum256([]byte(part.EncryptedContent)))
				}
			}
		}
	}
	return out
}

// refused notes, in the conversation key names, that who turned away the
// seals taken out of sent, the request it refused, to make left, the one
// asked in its place.
func refused(key, who string, sent, left []byte) {
	kept := map[[sha256.Size]byte]bool{}
	for _, s := range seals(left) {
		kept[s] = true
	}
	noteRefused(key, who, slices.DeleteFunc(seals(sent), func(s [sha256.Size]byte) bool { return kept[s] }))
}

// noteRefused notes that who turned away the sealed items of these hashes
// in the conversation key.
func noteRefused(key, who string, ss [][sha256.Size]byte) {
	if len(ss) == 0 {
		return
	}
	now := time.Now()
	refusedSeals.Lock()
	defer refusedSeals.Unlock()
	k := key + "|" + who
	r := refusedSeals.m[k]
	if r.seals == nil {
		r.seals = map[[sha256.Size]byte]bool{}
	}
	for _, s := range ss {
		r.seals[s] = true
	}
	r.at = now
	refusedSeals.m[k] = r
	if len(refusedSeals.m) > 4096 {
		for k, r := range refusedSeals.m {
			if now.Sub(r.at) > stickKeep {
				delete(refusedSeals.m, k)
			}
		}
	}
}

// withoutRefused takes out of a Responses request what who already
// refused in this conversation: sealed reasoning and compactions whole,
// any other item's sealed copy alone; the rest stays as it is.
func withoutRefused(key, who string, body []byte) ([]byte, bool) {
	k := key + "|" + who
	refusedSeals.Lock()
	r, ok := refusedSeals.m[k]
	if ok && time.Since(r.at) > stickKeep {
		delete(refusedSeals.m, k)
		ok = false
	}
	refusedSeals.Unlock()
	if !ok {
		return nil, false
	}
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return nil, false
	}
	items, isList := fastjson.InputList(q["input"])
	if !isList {
		return nil, false
	}
	kept, changed := items[:0:0], false
	for _, it := range items {
		var t sealedItem
		if fastjson.DecodeView(it, &t) == nil {
			if t.Enc != "" && r.seals[sha256.Sum256([]byte(t.Enc))] {
				if sealedKinds[t.Type] {
					changed = true
					continue
				}
				if b, ok := withoutItemSeal(it); ok {
					it, changed = b, true
				}
			}
			if t.Type == "agent_message" {
				if b, ok := codex.WithoutSealedAgentMessage(it, func(c string) bool {
					return r.seals[sha256.Sum256([]byte(c))]
				}); ok {
					it, changed = b, true
				}
			}
		}
		kept = append(kept, it)
	}
	if !changed {
		return nil, false
	}
	q["input"], _ = json.Marshal(kept)
	b, err := fastjson.Marshal(q)
	return b, err == nil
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
var sealedWho = struct {
	sync.Mutex
	m map[[sha256.Size]byte]sealing
}{m: map[[sha256.Size]byte]sealing{}}

type sealing struct {
	who string
	at  time.Time
}

// sealedWhoMost bounds sealedWho: past it, those not seen for stickKeep go,
// then any.
const sealedWhoMost = 1 << 16

// noteSealed notes that who sealed ss; a seal already known keeps its
// sealer, and is seen again now.
func noteSealed(who string, ss [][sha256.Size]byte) {
	if who == "" || len(ss) == 0 {
		return
	}
	now := time.Now()
	sealedWho.Lock()
	defer sealedWho.Unlock()
	for _, h := range ss {
		sg, ok := sealedWho.m[h]
		if !ok {
			sg.who = who
		}
		sg.at = now
		sealedWho.m[h] = sg
	}
	if len(sealedWho.m) <= sealedWhoMost {
		return
	}
	for h, sg := range sealedWho.m {
		if now.Sub(sg.at) > stickKeep {
			delete(sealedWho.m, h)
		}
	}
	for h := range sealedWho.m {
		if len(sealedWho.m) <= sealedWhoMost*3/4 {
			break
		}
		delete(sealedWho.m, h)
	}
}

// othersSeals is ss without what who is known to have sealed: what
// another sealed, or nobody known.
func othersSeals(who string, ss [][sha256.Size]byte) [][sha256.Size]byte {
	sealedWho.Lock()
	defer sealedWho.Unlock()
	return slices.DeleteFunc(slices.Clone(ss), func(h [sha256.Size]byte) bool {
		sg, ok := sealedWho.m[h]
		return ok && sg.who == who
	})
}

// attributeSeals notes, of a Responses request in the conversation key,
// the seals not known yet as sealed by who answered the conversation
// last, of cands: they came in its reply. Only a conversation more than
// one key or account may answer is read for them.
func attributeSeals(key string, cands []candidate, body []byte) {
	if len(cands) < 2 || !fastjson.BodyHas(body, "encrypted_content") {
		return
	}
	sticks.Lock()
	st, ok := stickOf(key)
	sticks.Unlock()
	if !ok {
		return
	}
	i := slices.IndexFunc(cands, func(c candidate) bool { return c.who() == st.who && c.model == st.model })
	if i < 0 {
		i = slices.IndexFunc(cands, func(c candidate) bool { return c.who() == st.who })
	}
	if i < 0 {
		return
	}
	noteSealed(cands[i].vendor(), seals(body))
}

// refuseOthers notes, when who refused sent in the conversation key as
// sealed elsewhere, what withoutSeals would take out of it that who
// didn't seal itself, as refused there; true when there was any, for
// sent to be asked again without it (withoutRefused) and the account's
// own seals still in, for its cache and its train of thought; all, when
// that was all withoutSeals takes out, so asking without every seal
// would ask the same again.
func refuseOthers(key, who string, sent []byte) (any, all bool) {
	left, ok := withoutSeals(sent)
	if !ok {
		return false, false
	}
	kept := map[[sha256.Size]byte]bool{}
	for _, h := range seals(left) {
		kept[h] = true
	}
	out := slices.DeleteFunc(seals(sent), func(h [sha256.Size]byte) bool { return kept[h] })
	ss := othersSeals(who, out)
	noteRefused(key, who, ss)
	return len(ss) > 0, len(ss) == len(out)
}

// withoutSeals takes out of a Responses request's input what is sealed,
// but a compaction, for one that can't read what another account sealed:
// the sealed reasoning, the model's private notes to itself, the sealed
// copy output token replay keeps of each item answered, a message, a call
// or a web search (#3887, hheei: the reasoning alone went, and the web
// search another ChatGPT account ran was refused again), and sealed
// agent_message MESSAGE items (#7830, leaving NEW_TASK intact). What was
// said and done stays.
func withoutSeals(body []byte) ([]byte, bool) {
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return nil, false
	}
	items, isList := fastjson.InputList(q["input"])
	if !isList {
		return nil, false
	}
	kept, changed := items[:0:0], false
	for _, it := range items {
		var t struct {
			Type string `json:"type"`
		}
		if fastjson.DecodeView(it, &t) == nil && t.Type == "reasoning" {
			changed = true
			continue
		}
		if b, ok := withoutItemSeal(it); ok {
			it, changed = b, true
		}
		if t.Type == "agent_message" {
			if b, ok := codex.WithoutSealedAgentMessage(it, nil); ok {
				it, changed = b, true
			}
		}
		kept = append(kept, it)
	}
	if !changed {
		return nil, false
	}
	q["input"], _ = json.Marshal(kept)
	b, err := fastjson.Marshal(q)
	return b, err == nil
}

// withoutItemSeal is an input item without its sealed copy
// (encrypted_content), every other byte as it came; false for one with
// nothing sealed, and for reasoning and a compaction (codex.KeepsSeal), whose
// seal is all there is of them.
func withoutItemSeal(it []byte) ([]byte, bool) {
	if codex.KeepsSeal[string(fastjson.MemberOrNil(it, "type"))] {
		return nil, false
	}
	if s, ok := fastjson.StringBytes(fastjson.MemberOrNil(it, "encrypted_content")); !ok || len(s) == 0 {
		return nil, false
	}
	return fastjson.WithoutTopMember(it, "encrypted_content"), true
}

// withoutCompaction takes out of a Responses request's input the sealed
// compaction of its earlier turns — OpenAI's, which no other vendor or
// account can read (waroy: Grok's "Could not decrypt the provided
// encrypted_content" with the reasoning already gone). What the turns
// since said and did stays; the summary of those before goes.
func withoutCompaction(body []byte) ([]byte, bool) {
	return withoutCompactionOf(body, compactionKinds)
}

// withoutRefusedCompaction is withoutCompaction for a request refused
// for what it has sealed: a context_compaction goes too, which
// withoutSeals leaves as a compaction (codex.KeepsSeal), so a conversation
// holding one was refused to the end (#3934).
func withoutRefusedCompaction(body []byte) ([]byte, bool) {
	return withoutCompactionOf(body, sealedCompactionKinds)
}

func withoutCompactionOf(body []byte, kinds []string) ([]byte, bool) {
	var q struct {
		Input []sealedItem `json:"input"`
	}
	if fastjson.Decode(body, &q) != nil {
		return nil, false
	}
	for _, it := range q.Input {
		if slices.Contains(kinds, it.Type) && it.Enc != "" {
			return withoutKinds(body, kinds...)
		}
	}
	return nil, false
}

// withoutKinds is a Responses request without its input items of these
// types.
func withoutKinds(body []byte, kinds ...string) ([]byte, bool) {
	var q map[string]json.RawMessage
	if fastjson.DecodeView(body, &q) != nil {
		return nil, false
	}
	items, isList := fastjson.InputList(q["input"])
	if !isList {
		return nil, false
	}
	kept := items[:0:0]
	for _, it := range items {
		var t struct {
			Type string `json:"type"`
		}
		if fastjson.DecodeView(it, &t) == nil && slices.Contains(kinds, t.Type) {
			continue
		}
		kept = append(kept, it)
	}
	if len(kept) == len(items) {
		return nil, false
	}
	q["input"], _ = json.Marshal(kept)
	b, err := fastjson.Marshal(q)
	return b, err == nil
}
