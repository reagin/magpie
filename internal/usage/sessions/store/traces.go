package store

import "time"

// TraceSpan is a recorded agent operation, model response, or tool execution.
type TraceSpan struct {
	Agent, Session, Turn, ID, Parent, Name, Kind, Model, Provider, Served string
	Start, End                                                            time.Time
	Input, Output                                                         string
	Tokens                                                                Tokens
	Reasoning                                                             int
	Error, Inferred                                                       bool
	Update                                                                bool
	Pending                                                               bool // ancestry only; export the root when the interaction finishes
}
