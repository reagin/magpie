package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// cliControl shares the SDK reply dispatcher with rewind, so unrelated or
// late control responses cannot acknowledge a safety-context update.
func (r *subscriptionRun) cliControl(request map[string]any) error {
	return r.cliControlWithin(context.Background(), request, claude.ControlWait)
}

// cliControlWithin is cliControl, answered within wait, while ctx lasts.
func (r *subscriptionRun) cliControlWithin(ctx context.Context, request map[string]any, wait time.Duration) error {
	reply, err := r.control(ctx, backend.RandomToken(), request, wait)
	if err != nil {
		return err
	}
	if reply.Subtype != "success" {
		return fmt.Errorf("Claude settings: %s", reply.Error)
	}
	return nil
}

// control asks request of Claude Code, as id, and is its answer, within
// wait while ctx lasts.
func (r *subscriptionRun) control(ctx context.Context, id string, request map[string]any, wait time.Duration) (claude.ControlReply, error) {
	ch := make(chan claude.ControlReply, 1)
	// one that ended says how, and the last it wrote to stderr: "Claude
	// Code ended" alone left the user nothing to act on
	what := fmt.Sprintf("answered magpie's %v request", request["subtype"])
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return claude.ControlReply{}, r.endedBefore(what)
	}
	if r.controls == nil {
		r.controls = map[string]chan claude.ControlReply{}
	}
	r.controls[id] = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.controls, id)
		r.mu.Unlock()
	}()
	line, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": id, "request": request})
	if err := r.tell(line); err != nil {
		return claude.ControlReply{}, err
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case reply, ok := <-ch:
		if !ok {
			return claude.ControlReply{}, r.endedBefore(what)
		}
		return reply, nil
	case <-ctx.Done():
		return claude.ControlReply{}, ctx.Err()
	case <-t.C:
		return claude.ControlReply{}, &claude.ControlUnanswered{What: fmt.Sprintf("%s in %s", what, wait)}
	}
}

// rewind tells the run's Claude Code to take its conversation back to
// before the user message turn, stopping a reply under way, as its SDK's
// rewindConversation does.
func (r *subscriptionRun) rewind(turn string) error {
	id := "rewind-" + backend.RandomToken()[:12]
	ch := make(chan claude.ControlReply, 1)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errors.New("the run ended")
	}
	if r.controls == nil {
		r.controls = map[string]chan claude.ControlReply{}
	}
	r.controls[id] = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.controls, id)
		r.mu.Unlock()
	}()
	line, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": id,
		"request": map[string]any{"subtype": "rewind_conversation", "target_message_uuid": turn, "interrupt_if_running": true}})
	if err := r.tell(line); err != nil {
		return err
	}
	t := time.NewTimer(claude.RewindLongest)
	defer t.Stop()
	select {
	case reply, ok := <-ch:
		switch {
		case !ok:
			return errors.New("the run ended")
		case reply.Subtype != "success":
			return fmt.Errorf("Claude Code refused it: %s", reply.Error)
		case !reply.Response.Rewound:
			return errors.New("Claude Code did not rewind")
		}
		return nil
	case <-t.C:
		return errors.New("Claude Code did not answer in " + claude.RewindLongest.String())
	}
}

// answered hands a control_response to the request waiting on it.
func (r *subscriptionRun) answered(raw json.RawMessage) {
	var reply claude.ControlReply
	if json.Unmarshal(raw, &reply) != nil {
		return
	}
	r.mu.Lock()
	ch := r.controls[reply.RequestID]
	delete(r.controls, reply.RequestID)
	r.mu.Unlock()
	if ch != nil {
		ch <- reply
	}
}
