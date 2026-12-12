package sessions

import (
	"bytes"
	"cmp"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
)

// WorkBuddy's calls, read from the same lines its session summary is
// (workbuddy.go): a reply's usage is in providerData.usage of its assistant
// message (or its last function call), named by that reply's
// providerData.messageId. One line per reply carries it.
//
// As with dsh and ZCode, the Sessions page read these all along and the
// usage ledger did not, so WorkBuddy's tokens never reached the Usage page.
//
// A call WorkBuddy made to magpie's own gateway is not read here: the
// gateway logs it itself, with the provider and account that really
// answered, and this file has neither to pair it with (workbuddy.Gateway).

// workbuddyCallFiles are WorkBuddy's sessions as call sources. The subagent
// files under a session's subagents/ are its own calls to keep, as dsh's are
// (dshCallFiles): a call carries its id whatever file it was written in.
// Nothing in this path reads a file's main — that is the Sessions page's own
// mark for a session's file rather than a subagent's — so it is left as
// workbuddyFiles set it.
func workbuddyCallFiles() []store.File {
	return workbuddyFiles()
}

// codebuddyCallFiles are CodeBuddy Code's sessions as call sources (#1779).
// CodeBuddy Code is WorkBuddy's CLI sibling: the same projects/<cwd>/<id>.jsonl
// files, the same providerData.usage on a reply's function_call and assistant
// message lines, and the same models.json, so its calls are read as
// WorkBuddy's are, from its own folder.
func codebuddyCallFiles() []store.File {
	return codebuddyFiles()
}

func buddyCallsBegin(st *store.CallFile, f store.File) {
	st.Session = strings.TrimPrefix(f.Key, f.Agent+":")
	sum, ids := workbuddy.BuddyGatewayIDs(workbuddy.BuddyDir(f.Agent))
	st.Buddy = &store.BuddyCallCarry{ModelsStamp: sum, Gateway: ids}
}

func buddyCallsKept(st *store.CallFile) bool {
	if st.Buddy == nil {
		return false
	}
	sum, _ := workbuddy.BuddyGatewayIDs(workbuddy.BuddyDir(st.Agent))
	return st.Buddy.ModelsStamp == sum
}

// buddyGatewayCall is buddyGateway for a usage line of the read st is in.
func buddyGatewayCall(st *store.CallFile, id string) bool {
	if st.Buddy.Gateway == nil {
		_, st.Buddy.Gateway = workbuddy.BuddyGatewayIDs(workbuddy.BuddyDir(st.Agent))
	}
	return workbuddy.BuddyGatewayIn(st.Buddy.Gateway, id)
}

// buddyCallLine reads WorkBuddy's or CodeBuddy Code's usage lines, which repeat
// the same messageId as a reply goes on, so the last line for a reply is the
// one that counts. A reply WorkBuddy brought over from its older history
// names no messageId at all, and each of those is a call of its own, as the
// summary reader counts them (workbuddyLine replaces the call before it only
// when the id is the same non-empty one).
func buddyCallLine(st *store.CallFile, b []byte) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || len(b) > store.MaxLine || !bytes.Contains(b, workbuddy.Usage) {
		return
	}
	var l workbuddy.Line
	if json.Unmarshal(b, &l) != nil || l.ProviderData.Usage == nil {
		return
	}
	// A zero-token usage line still ends the previous reply's run, as the
	// summary reader counts it, even though it adds no call of its own
	id := st.Str(l.ProviderData.MessageID)
	if c, ok := workbuddyCall(st, l, b); ok {
		if n := len(st.Calls); c.Msg != "" && c.Msg == st.Buddy.Last && n > 0 && st.Calls[n-1].Msg == c.Msg {
			st.Calls[n-1] = c
			if st.Dirty != nil {
				st.Dirty[n-1] = true
			}
		} else {
			st.Calls = append(st.Calls, c)
		}
	}
	st.Buddy.Last = id
}

// workbuddyCall is a line's providerData.usage as a call: the reply's model,
// its tokens (input with the cache read and written taken out of it, as its
// summary counts them) and the time it was written.
func workbuddyCall(st *store.CallFile, l workbuddy.Line, b []byte) (store.Call, bool) {
	// a call made to magpie's gateway is the gateway's record to keep, not
	// this one's: see workbuddy.Gateway
	if buddyGatewayCall(st, l.ProviderData.RequestModel) {
		return store.Call{}, false
	}
	u := l.ProviderData.Usage
	if u == nil {
		return store.Call{}, false
	}
	t := numTS(b)
	if t.IsZero() {
		return store.Call{}, false
	}
	in, out := cmp.Or(u.Input, u.OldInput), cmp.Or(u.Output, u.OldOutput)
	read := u.InputDetails.Sum("cached_tokens") + u.OldDetails.Sum("cached_tokens")
	write := cmp.Or(u.CacheWrite, u.OldCacheWrite)
	c := store.Call{
		Agent:   st.Agent,
		Time:    t,
		Session: st.Session,
		Model:   st.Str(cmp.Or(l.ProviderData.Model, l.ProviderData.RequestModel)),
		Msg:     st.Str(l.ProviderData.MessageID),
		Tokens:  store.Tokens{Input: max(0, in-read-write), Output: out, CacheRead: read, CacheWrite: write},
	}
	if c.Session == "" {
		c.Session = st.Str(l.SessionID)
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	return c, true
}
