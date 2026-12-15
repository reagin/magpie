package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

// Reading a saved provider's fields from the page: its type, proxy and
// certificates, queue, prices, rates and limits.

// typed is the saved provider p as the editor's form has it (in), for
// Refresh and Test models before a Save: a key pasted to replace the saved
// one is the one asked with, and the URLs, headers, extra body and proxy
// typed are where and how. Nothing is saved. What the form left blank (the
// key above all) is the saved one's; the provider's other keys are kept. A
// Vertex AI provider's project, location, credentials file and service
// account are the ones typed, spelled as a Save keeps them, unless no
// project is.
func typed(p, in provider.Provider, proxy *string, insecureTLS, http1 *bool) provider.Provider {
	if k := strings.TrimSpace(in.Key); k != "" && k != p.Key {
		p.Key, p.KeyName, p.KeyProtocol, p.KeyWeight, p.KeyPlan = k, "", "", 0, ""
	}
	if v := in.Vertex.Normal(); p.IsVertex() && (v != nil && v.Project != "" || in.Vertex != nil && p.Key != "") {
		p.Vertex = v // with a key the project may be none: express mode
	}
	for _, f := range []struct {
		to *string
		v  string
	}{{&p.Chat, in.Chat}, {&p.Responses, in.Responses}, {&p.Anthropic, in.Anthropic}, {&p.Gemini, in.Gemini}, {&p.Decide, in.Decide}, {&p.ModelsURL, in.ModelsURL}} {
		if v := strings.TrimSpace(f.v); v != "" {
			*f.to = v
		}
	}
	// a System One URL typed as the endpoint itself (…/v1/systemone) is
	// asked as a Save keeps it, at its root (provider.DecideBase)
	p.Decide = provider.DecideBase(provider.WithScheme(p.Decide, "https"))
	if in.Headers != nil {
		p.Headers = in.Headers
	}
	if in.ExtraBody != nil {
		p.ExtraBody = in.ExtraBody
	}
	if proxy != nil {
		p.Proxy = *proxy
	}
	// asked unsaved as it would be saved: Via applies each setting only
	// when the provider takes it (TakesInsecureTLS, TakesHTTP1)
	if insecureTLS != nil {
		p.InsecureTLS = *insecureTLS
	}
	if http1 != nil {
		p.HTTP1 = *http1
	}
	return p
}

// unsavedProvider is the provider an Add form would make, before its
// Save, for a test of it: the one it copies (copyOf) with that one's key,
// else its preset's, else none, which typed then fills in from the form.
// Its id is none, so nothing a test writes back (a base URL answered only
// under the /v1 it was typed without) reaches a saved provider.
func unsavedProvider(in provider.Provider, copyOf string) (provider.Provider, error) {
	var p provider.Provider
	if copyOf != "" {
		saved, err := provider.Find(copyOf)
		if err != nil {
			return p, err
		}
		p = *saved
	} else if pr, err := provider.FromPreset(in.Preset); err == nil {
		p = pr
	}
	p.ID = ""
	p.Name = cmp.Or(strings.TrimSpace(in.Name), p.Name, "the vendor")
	return p, nil
}

// withCerts is p with the client certificate, key and server CA a save
// or an unsaved test typed (#5596; the connect addresses, Resolve, and a
// Remote magpie's other addresses with them), each one left out kept from old (nil:
// none); a ~ is taken as home, as a save keeps it, so an unsaved test
// reads the same files.
func withCerts(p provider.Provider, old *provider.Provider, cert, key, ca, pin *string, resolve *map[string][]string, addrs *[]string) provider.Provider {
	var kept provider.Provider
	if old != nil {
		kept = *old
	}
	pick := func(typed *string, was string) string {
		if typed == nil {
			return was
		}
		v, err := provider.CertPath(*typed)
		if err != nil {
			return strings.TrimSpace(*typed) // the save says why
		}
		return v
	}
	p.ClientCert = pick(cert, kept.ClientCert)
	p.ClientKey = pick(key, kept.ClientKey)
	p.ServerCA = pick(ca, kept.ServerCA)
	p.ServerPin = kept.ServerPin
	if pin != nil {
		p.ServerPin = strings.TrimSpace(*pin) // Save keeps it as netproxy.NormalPin has it, or says why
	}
	p.Resolve = kept.Resolve
	if resolve != nil {
		p.Resolve = *resolve // Save keeps it as netproxy.CheckResolve has it, or says why
	}
	p.Addresses = kept.Addresses
	if addrs != nil {
		p.Addresses = *addrs // Save writes them as the base URL is, or says why
	}
	return p
}

// queueOf is a save's queueLimit or queueWait: keep when the save left it
// out, 0 for null, else the number.
func queueOf(raw json.RawMessage, what string) (n int, keep bool, err error) {
	if len(raw) == 0 {
		return 0, true, nil
	}
	var v *int
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, false, fmt.Errorf("the %s must be a whole number, not %s", what, raw)
	}
	if v == nil {
		return 0, false, nil
	}
	return *v, false, nil
}

// priceRateOf is a save's priceRate: keep when the save left it out, 0
// for null, else the rate.
func priceRateOf(raw json.RawMessage) (r float64, keep bool, err error) {
	if len(raw) == 0 {
		return 0, true, nil
	}
	var n *float64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, fmt.Errorf("a price rate is a number, like 0.8, not %s", raw)
	}
	if n == nil {
		return 0, false, nil
	}
	if bad := provider.PriceRateOK(*n); bad != "" {
		return 0, false, fmt.Errorf("%s, not %v", bad, *n)
	}
	return *n, false, nil
}

// topUpRateOf is a save's topUpRate: keep when the save left it out, 0
// for null, else the rate.
func topUpRateOf(raw json.RawMessage) (r float64, keep bool, err error) {
	if len(raw) == 0 {
		return 0, true, nil
	}
	var n *float64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, fmt.Errorf("a top-up rate is a number, like 0.07, not %s", raw)
	}
	if n == nil {
		return 0, false, nil
	}
	if bad := provider.TopUpRateOK(*n); bad != "" {
		return 0, false, fmt.Errorf("%s, not %v", bad, *n)
	}
	return *n, false, nil
}

// rateReadHoursOf is a save's rateReadHours: keep when the save left it
// out, 0 for null, else the hours.
func rateReadHoursOf(raw json.RawMessage) (h int, keep bool, err error) {
	if len(raw) == 0 {
		return 0, true, nil
	}
	var n *int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, fmt.Errorf("rates are read every whole number of hours, like 3, not %s", raw)
	}
	if n == nil {
		return 0, false, nil
	}
	if bad := provider.RateReadHoursOK(*n); bad != "" {
		return 0, false, fmt.Errorf("%s, not %d", bad, *n)
	}
	return *n, false, nil
}

// rateWindowsOf is a save's rateWindows: keep when the save left it out,
// none for null or an empty list, else the windows as checked
// (CheckRateWindows).
func rateWindowsOf(raw json.RawMessage) (ws []provider.RateWindow, keep bool, err error) {
	if len(raw) == 0 {
		return nil, true, nil
	}
	var list *[]provider.RateWindow
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, false, fmt.Errorf("rate windows are a list of windows, not %s", raw)
	}
	if list == nil || len(*list) == 0 {
		return nil, false, nil
	}
	if bad := provider.CheckRateWindows(*list); bad != "" {
		return nil, false, errors.New(bad)
	}
	return *list, false, nil
}

// concurrencyOf is a save's maxConcurrency: keep when the save left it
// out, nil for null (the plugin's, or none), else the number, 0 for none.
func concurrencyOf(raw json.RawMessage) (n *int, keep bool, err error) {
	return limitOf(raw, "max concurrent requests")
}

// limitOf is a save's limit named what, read as concurrencyOf reads
// maxConcurrency: keep when left out, nil for null, else 0 to 1000.
func limitOf(raw json.RawMessage, what string) (n *int, keep bool, err error) {
	if len(raw) == 0 {
		return nil, true, nil
	}
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, false, fmt.Errorf("%s must be a whole number, not %s", what, raw)
	}
	if n != nil && (*n < 0 || *n > 1000) {
		return nil, false, fmt.Errorf("%s must be from 0 to 1000, not %d", what, *n)
	}
	return n, false, nil
}
