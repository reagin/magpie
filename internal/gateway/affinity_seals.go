package gateway

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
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
func (s *Server) refused(key, who string, sent, left []byte) {
	kept := map[[sha256.Size]byte]bool{}
	for _, h := range seals(left) {
		kept[h] = true
	}
	s.noteRefused(key, who, slices.DeleteFunc(seals(sent), func(h [sha256.Size]byte) bool { return kept[h] }))
}

// noteRefused notes that who turned away the sealed items of these hashes
// in the conversation key.
func (s *Server) noteRefused(key, who string, ss [][sha256.Size]byte) {
	if len(ss) == 0 {
		return
	}
	now := time.Now()
	s.refusedSeals.Lock()
	defer s.refusedSeals.Unlock()
	k := key + "|" + who
	r := s.refusedSeals.m[k]
	if r.seals == nil {
		r.seals = map[[sha256.Size]byte]bool{}
	}
	for _, h := range ss {
		r.seals[h] = true
	}
	r.at = now
	s.refusedSeals.m[k] = r
	if len(s.refusedSeals.m) > 4096 {
		for k, r := range s.refusedSeals.m {
			if now.Sub(r.at) > stickKeep {
				delete(s.refusedSeals.m, k)
			}
		}
	}
}

// withoutRefusedSeals takes out of a Responses request what who already
// refused in this conversation: sealed reasoning and compactions whole,
// any other item's sealed copy alone; the rest stays as it is.
func (s *Server) withoutRefusedSeals(key, who string, body []byte) ([]byte, bool) {
	k := key + "|" + who
	s.refusedSeals.Lock()
	r, ok := s.refusedSeals.m[k]
	if ok && time.Since(r.at) > stickKeep {
		delete(s.refusedSeals.m, k)
		ok = false
	}
	s.refusedSeals.Unlock()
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

type sealing struct {
	who string
	at  time.Time
}

// sealedWhoMost bounds sealedWho: past it, those not seen for stickKeep go,
// then any.
const sealedWhoMost = 1 << 16

// noteSealed notes that who sealed ss; a seal already known keeps its
// sealer, and is seen again now.
func (s *Server) noteSealed(who string, ss [][sha256.Size]byte) {
	if who == "" || len(ss) == 0 {
		return
	}
	now := time.Now()
	s.sealedWho.Lock()
	defer s.sealedWho.Unlock()
	for _, h := range ss {
		sg, ok := s.sealedWho.m[h]
		if !ok {
			sg.who = who
		}
		sg.at = now
		s.sealedWho.m[h] = sg
	}
	if len(s.sealedWho.m) <= sealedWhoMost {
		return
	}
	for h, sg := range s.sealedWho.m {
		if now.Sub(sg.at) > stickKeep {
			delete(s.sealedWho.m, h)
		}
	}
	for h := range s.sealedWho.m {
		if len(s.sealedWho.m) <= sealedWhoMost*3/4 {
			break
		}
		delete(s.sealedWho.m, h)
	}
}

// othersSeals is ss without what who is known to have sealed: what
// another sealed, or nobody known.
func (s *Server) othersSeals(who string, ss [][sha256.Size]byte) [][sha256.Size]byte {
	s.sealedWho.Lock()
	defer s.sealedWho.Unlock()
	return slices.DeleteFunc(slices.Clone(ss), func(h [sha256.Size]byte) bool {
		sg, ok := s.sealedWho.m[h]
		return ok && sg.who == who
	})
}

// attributeSeals notes, of a Responses request in the conversation key,
// the seals not known yet as sealed by who answered the conversation
// last, of cands: they came in its reply. Only a conversation more than
// one key or account may answer is read for them.
func (s *Server) attributeSeals(key string, cands []candidate, body []byte) {
	if len(cands) < 2 || !fastjson.BodyHas(body, "encrypted_content") {
		return
	}
	s.sticks.Lock()
	st, ok := s.stickOf(key)
	s.sticks.Unlock()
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
	s.noteSealed(cands[i].vendor(), seals(body))
}

// refuseOthers notes, when who refused sent in the conversation key as
// sealed elsewhere, what withoutSeals would take out of it that who
// didn't seal itself, as refused there; true when there was any, for sent
// to be asked again without it (withoutRefusedSeals) and the account's
// own seals still in, for its cache and its train of thought; all, when
// that was all withoutSeals takes out, so asking without every seal would
// ask the same again.
func (s *Server) refuseOthers(key, who string, sent []byte) (any, all bool) {
	left, ok := withoutSeals(sent)
	if !ok {
		return false, false
	}
	kept := map[[sha256.Size]byte]bool{}
	for _, h := range seals(left) {
		kept[h] = true
	}
	out := slices.DeleteFunc(seals(sent), func(h [sha256.Size]byte) bool { return kept[h] })
	ss := s.othersSeals(who, out)
	s.noteRefused(key, who, ss)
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
