package sessions

import (
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// agyCall is a model's step as a call.
func agyCall(st *store.CallFile, s agy.Step) (store.Call, bool) {
	if s.Source != "MODEL" || s.Step == nil || s.Input == nil || s.Output == nil {
		return store.Call{}, false
	}
	t, err := time.Parse(time.RFC3339, s.CreatedAt)
	if err != nil {
		return store.Call{}, false
	}
	c := store.Call{Agent: "agy", Time: t, Session: st.Session, File: st.Path, Tokens: store.Tokens{Input: *s.Input, Output: *s.Output}}
	if s.CacheRead != nil {
		c.CacheRead = *s.CacheRead
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	c.Msg = st.Str("agy:" + st.Session + ":" + strconv.Itoa(*s.Step))
	return c, true
}
