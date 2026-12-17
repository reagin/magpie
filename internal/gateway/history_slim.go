package gateway

import "encoding/json"

// slimRoute is what the history keeps of a route once its day is older
// than historyDays, or past historyBytes (daylog's Slim): the way the
// request went — who sent it, what it asked for, who was to answer it and
// how each try ended — kept for good, so the Requests page opens any
// request it lists on the Routing page's diagram. What made the route
// heavy goes: the prompt's parts, what masking swapped, the weighing's
// readings, the rules' reasons and every timing, which the usage log's row
// of it has (Record.TTFT…). Its tokens and cost are the usage log's
// (fillUsage), as a whole day's are. nil for a line that isn't a route.
func slimRoute(line []byte) []byte {
	var r Route
	if json.Unmarshal(line, &r) != nil || r.ID == 0 {
		return nil
	}
	r.CapHeld, r.TitleLink, r.Subagent, r.Nested, r.Affinity, r.Masked, r.Prompt = nil, nil, nil, nil, nil, nil, nil
	r.Usage, r.Tokens, r.Output, r.Reasoning = nil, 0, 0, 0
	r.TTFT, r.FirstText, r.FirstReasoning, r.ReasoningHidden, r.Flow = 0, 0, 0, false, 0
	r.Sent, r.Own, r.Retried, r.Queued, r.Masking = 0, 0, 0, 0, 0
	r.Bytes, r.ContentAt, r.EstTok, r.Phase, r.Held = 0, 0, 0, "", ""
	r.ResponseID, r.LastConvs = "", nil
	if r.Rule != nil {
		r.Rule = &RuleHit{N: r.Rule.N, Use: r.Rule.Use}
	}
	if g := r.Group; g != nil {
		r.Group = &GroupRef{ID: g.ID, Ref: g.Ref, Name: g.Name, Routing: g.Routing, Affinity: g.Affinity, Auto: g.Auto, Sink: g.Sink}
	}
	r.Order, r.Left = slimSeats(r.Order), slimSeats(r.Left)
	if r.Order == nil {
		r.Order = []Weighed{} // the page reads it as a list
	}
	tries := make([]Try, len(r.Tries))
	for i, t := range r.Tries {
		tries[i] = Try{ID: t.ID, Model: t.Model, Effort: t.Effort, Picked: t.Picked, Fixed: t.Fixed, RuleEffort: t.RuleEffort,
			MappedFrom: t.MappedFrom, Fast: t.Fast, Start: t.Start, Done: t.Done, Status: t.Status, Millis: t.Millis,
			SentBy: t.SentBy, Entry: t.Entry, Served: t.Served, Swapped: t.Swapped, Routed: t.Routed, Wire: t.Wire,
			Upstream: t.Upstream, Counted: t.Counted, Pin: t.Pin, Tier: t.Tier, TierServed: t.TierServed,
			Fail: t.Fail, Error: t.Error, Rest: t.Rest, Passed: t.Passed, Kept: t.Kept, Gone: t.Gone, Earlier: t.Earlier}
	}
	r.Tries = tries
	b, err := json.Marshal(r)
	if err != nil {
		return nil
	}
	return b
}

// slimSeats are ws as the diagram names them, without the readings they
// were weighed by.
func slimSeats(ws []Weighed) []Weighed {
	if ws == nil {
		return nil
	}
	out := make([]Weighed, len(ws))
	for i, w := range ws {
		out[i] = Weighed{ID: w.ID, Provider: w.Provider, Name: w.Name, Icon: w.Icon, Preset: w.Preset, Who: w.Who, User: w.User,
			Kind: w.Kind, Agent: w.Agent, Plan: w.Plan, Model: w.Model, Fixed: w.Fixed, Fast: w.Fast, Ultra: w.Ultra,
			Routing: w.Routing, Fallback: w.Fallback, Rest: w.Rest, StandIn: w.StandIn, Held: w.Held, HeldBy: w.HeldBy}
	}
	return out
}
