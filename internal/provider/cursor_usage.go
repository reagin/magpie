package provider

// gateway: Cursor ("cursor") is a built-in subscription here, never moved
// onto a plugin (Moved), so its sign-ins, models, requests and usage are
// all this code's.

// How much of a Cursor plan's included usage is gone, as the CLI's own
// usage view reads it: the dashboard's current period, split into the
// Cursor Models and Other Models pools.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/provider/cursor"
)

// cursorToken is the access token cursor-agent signed in with, in its
// auth.json.
func cursorToken() (string, error) {
	if discoveryOff() {
		return "", errAccountDiscoveryOff
	}
	if tok := readCursorToken(); tok != "" {
		return tok, nil
	}
	return "", errorf("cursor-agent is not signed in")
}

func cursorSubscriptionUsage(ctx context.Context, plan string) SubscriptionQuota {
	q := SubscriptionQuota{Provider: "cursor", Name: "Cursor", Icon: "cursor", Plan: plan, Windows: []QuotaWindow{}}
	if holding(ctx) {
		q.Error = errNotAsked.Error()
		return q
	}
	tok, err := cursorToken()
	if err == nil {
		q.Windows, err = cursorWindows(ctx, tok)
	}
	if err != nil {
		q.Error = err.Error()
	}
	return q
}

// cursorDashboard posts {} to one of Cursor's DashboardService methods and
// decodes its reply into v.
func cursorDashboard(ctx context.Context, token, method string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cursor.API+"/aiserver.v1.DashboardService/"+method, bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &accountStatusError{status: res.StatusCode}
	}
	return json.Unmarshal(b, v)
}

// cursorWindows: the plan's included usage this billing period. An
// enterprise plan reports spend instead, and gets no windows. An account
// that may spend on-demand once its included usage is gone (a team or
// enterprise that pays for more, #1476) is still served when the pools are
// spent, so they are shown aside, and its On-demand spend is what can run
// out: at its limit, or never when it has none.
func cursorWindows(ctx context.Context, token string) ([]QuotaWindow, error) {
	var data cursor.Period
	var hard *cursor.HardLimit
	done := make(chan struct{})
	go func() {
		defer close(done)
		var h cursor.HardLimit
		if cursorDashboard(ctx, token, "GetHardLimit", &h) == nil {
			hard = &h
		}
	}()
	err := cursorDashboard(ctx, token, "GetCurrentPeriodUsage", &data)
	<-done
	if err != nil {
		return []QuotaWindow{}, err
	}
	if data.PlanUsage == nil {
		return []QuotaWindow{}, nil
	}
	var resets *time.Time
	if ms, err := strconv.ParseInt(data.BillingCycleEnd, 10, 64); err == nil && ms > 0 {
		t := time.UnixMilli(ms)
		resets = &t
	}
	u := data.PlanUsage
	inCursorPool := func(model string) bool {
		model = cursor.PoolBase(model)
		if model == "auto" {
			model = "default" // the CLI's Auto is default in Cursor's API
		}
		// the server names a family (grok-4.8); the CLI asks for one at an
		// effort or speed (grok-4.8-high-fast)
		return slices.ContainsFunc(data.AutoBucketModels, func(m string) bool { return cursor.PoolBase(m) == model }) || cursor.FirstPartyModel(model)
	}
	od := cursor.OnDemandOf(data, hard)
	pooled := od.Kind == "fixed" || od.Kind == "unlimited"
	// the two pools fit the line; the total goes in its tooltip
	ws := []QuotaWindow{
		{Name: "Cursor Models", Used: u.Auto, ResetsAt: resets, matches: inCursorPool, Aside: pooled},
		{Name: "Other Models", Used: u.API, ResetsAt: resets, matches: func(model string) bool { return !inCursorPool(model) }, Aside: pooled},
	}
	switch od.Kind {
	case "fixed":
		display := cursor.Dollars(od.Used) + " / " + cursor.Dollars(od.Limit)
		if od.Pool {
			display += " (you: " + cursor.Dollars(od.Mine) + ")"
		}
		ws = append(ws, QuotaWindow{Name: "On-demand", Used: max(0, min(100, 100*od.Used/od.Limit)), Display: display, ResetsAt: resets})
	case "unlimited":
		ws = append(ws, QuotaWindow{Name: "On-demand", Display: cursor.Dollars(od.Used), ResetsAt: resets, Aside: true})
	}
	return append(ws, QuotaWindow{Name: "Total", Used: u.Total, ResetsAt: resets, Aside: true}), nil
}
