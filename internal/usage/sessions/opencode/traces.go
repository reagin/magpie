package opencode

import (
	"encoding/json"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

func TraceMessages(f store.File, budget *int64) [][]byte {
	var out [][]byte
	for _, b := range f.M().Oc.Messages(f.M().SID) {
		if *budget <= 0 {
			break
		}
		*budget -= int64(len(b))
		out = append(out, b)
	}
	return out
}

func TraceParts(f store.File, mid string, budget *int64) [][]byte {
	var out [][]byte
	for _, b := range f.M().Oc.Parts(mid) {
		if *budget <= 0 {
			break
		}
		*budget -= int64(len(b))
		out = append(out, b)
	}
	return out
}

type TracePart struct {
	ID, Type, Text, Name, Tool, CallID string
	Synthetic, Ignored                 bool
	Time                               struct{ Created, Ran, Completed int64 }
	State                              struct {
		Status                        string
		Input, Output, Content, Error json.RawMessage
		Time                          struct{ Start, End int64 }
	}
}

type TraceMessage struct {
	ID, Type, Role, ParentID, ModelID, ProviderID, Finish, Text string
	Model                                                       struct{ ID, ProviderID string }
	Time                                                        struct{ Created, Completed int64 }
	Tokens                                                      *struct {
		Input, Output, Reasoning int
		Cache                    struct{ Read, Write int }
	}
	Error   json.RawMessage
	Content []TracePart
}
