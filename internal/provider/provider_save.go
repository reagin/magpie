package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/settings"
)

// Slug derives an id from a name: "My Relay" → "my-relay".
func Slug(name string) string {
	// Fast check: already a canonical lowercase [a-z0-9-] slug with no
	// leading, trailing, or consecutive '-'.
	n := len(name)
	if n == 0 {
		return ""
	}
	nonASCII := false
	clean := name[0] != '-' && name[n-1] != '-'
	prevDash := false
	for i := range n {
		c := name[i]
		if c >= 0x80 {
			nonASCII = true
			clean = false
			break
		}
		if ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			prevDash = false
		} else if c == '-' && !prevDash {
			prevDash = true
		} else {
			clean = false
		}
	}
	if clean {
		return name
	}
	var stack [64]byte
	var b []byte
	if !nonASCII {
		if n <= len(stack) {
			b = stack[:0]
		} else {
			b = make([]byte, 0, n)
		}
		pending := false
		for i := range n {
			c := name[i]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
				if pending {
					b = append(b, '-')
					pending = false
				}
				b = append(b, c)
			} else if len(b) > 0 {
				pending = true
			}
		}
		return string(b)
	}
	low := strings.ToLower(name)
	b = make([]byte, 0, len(low))
	pending := false
	for _, r := range low {
		if ('a' <= r && r <= 'z') || ('0' <= r && r <= '9') {
			if pending {
				b = append(b, '-')
				pending = false
			}
			b = append(b, byte(r))
		} else if len(b) > 0 {
			pending = true
		}
	}
	return string(b)
}

// Save adds or replaces a provider.
func Save(p Provider) error { return save(p, false) }

// SavePicks is Save of a provider whose picks (Models) the user has just
// made, looking at its list as it is now: in an editor, the TUI's toggles
// or `models=`. The list is kept with them as the list they were picked
// from (PickedFrom) even when they are the picks saved before. A model
// listed since and served beside those picks (withNewlyListed), which the
// editor shows ticked, is then left out when the user unticks it: kept
// with the old list, it was new again and came back on every Save (Alex
// on Discord: OpenCode Go's free models, Zen's listed beside them since
// 12-02, couldn't be unticked). Save of the same picks for anything else
// (a rename, a proxy) keeps the list they were picked from.
func SavePicks(p Provider) error { return save(p, true) }

func save(p Provider, picked bool) error {
	// a key given a Vertex AI provider is refused here, before normalize
	// drops it: it would never be sent
	if p.IsVertex() && len(p.Keys) > 0 {
		return errors.New("Google Vertex AI takes one API key")
	}
	// a base URL with no key is refused before normalize drops it
	if p.IsVertex() && p.Vertex != nil && strings.TrimSpace(p.Vertex.BaseURL) != "" && strings.TrimSpace(p.Key) == "" {
		return errors.New("a base URL is for an API key: Google credentials are sent only to Google's own address")
	}
	p = normalize(p)
	p.IconURL = "" // import-only: never stored
	// where a picture came from goes only with that picture
	if p.IconFrom = strings.TrimSpace(p.IconFrom); !strings.HasPrefix(p.Icon, iconPrefix) {
		p.IconFrom = ""
	}
	if p.ID == "" {
		p.ID = Slug(p.Name)
	}
	// an id stored already is the provider's, whatever it is: one put in
	// providers.json by hand ("b.ai") was refused on every Save, so the
	// editor could neither change it nor rename it to one that is right
	// (01huadalang on Discord: 我不管改成什么都显示不能用 b.ai)
	if p.ID == "" || p.ID != Slug(p.ID) && !stored(p.ID) {
		return fmt.Errorf("provider id must be lowercase letters, digits and dashes, not %q", p.ID)
	}
	if p.ID == "magpie" {
		return errors.New(`"magpie" is what agents call the gateway itself; pick another id`)
	}
	if p.ID == strings.TrimSuffix(GroupPrefix, "/") {
		return errors.New(`"group" starts the ids of routing groups; pick another id`)
	}
	if p.ID == autoID && !stored(p.ID) { // one saved before keeps it (autoRefsOn)
		return errAutoID
	}
	if err := settings.CheckProxy(p.Proxy); err != nil {
		return err
	}
	if err := checkAccountProxies(p.AccountProxies); err != nil {
		return err
	}
	if p.Name == "" {
		p.Name = p.ID
	}
	if _, ok := find(Accounts(), p.ID); ok || p.ID == "kiro" && (p.Key != "" || stored(p.ID)) {
		// an account keeps only the user's model picks; the rest is the
		// agent's own sign-in. One the user removed stays removed: only
		// ShowAccount brings it back. Kiro's alone also keeps a key, which
		// it takes in place of a sign-in — so saving one is how a Kiro
		// that isn't signed in is added.
		key := ""
		if p.ID == "kiro" {
			key = p.Key
		}
		p = accountSettings(Provider{ID: p.ID, Key: key, Hidden: hiddenAccount(p.ID), Quiet: quietAccount(p.ID), Tucked: tuckedAccount(p.ID)}, p)
	} else {
		p.AccountProxies = keyProxies(p) // a provider of keys proxies each key apart
		if subscriptionID(p.ID) && !stored(p.ID) {
			// taken, it would hide that subscription once signed in
			return fmt.Errorf("%q is the id of the %s subscription; pick another name", p.ID, p.ID)
		}
		if p.IsVertex() {
			if err := p.Vertex.check(p.Key != ""); err != nil {
				return err
			}
		} else if !hasEndpoint(p) {
			if p.Preset == AzurePreset {
				return errors.New("Azure OpenAI needs your resource's endpoint, e.g. https://<resource>.openai.azure.com")
			}
			return errors.New("a provider needs a base URL")
		}
		if p.InsecureTLS && !p.TakesInsecureTLS() {
			return fmt.Errorf("%s is a preset's: only a provider you added with your own base URL can skip the certificate check", p.Name)
		}
		if len(p.Resolve) > 0 {
			if !p.TakesResolve() {
				return fmt.Errorf("%s: a connect address is only for a provider you added with a base URL of its own, or a preset you pointed at your own server", p.ID)
			}
			r, err := netproxy.CheckResolve(p.Resolve)
			if err != nil {
				return fmt.Errorf("%s: %w", p.ID, err)
			}
			p.Resolve = r
		}
		if err := p.checkAddresses(); err != nil {
			return err
		}
		if p.HTTP1 && !p.TakesHTTP1() {
			return fmt.Errorf("%s: only a provider you added with your own base URL or Remote magpie can be held to HTTP/1.1", p.Name)
		}
		if v := strings.TrimSpace(p.ServerPin); v != "" {
			if p.ServerPin = netproxy.NormalPin(v); p.ServerPin == "" {
				return fmt.Errorf("%s: %q isn't a certificate's SHA-256 fingerprint (64 hex digits)", p.ID, v)
			}
			if !p.TakesServerPin() {
				return fmt.Errorf("%s: a trusted server certificate is only for an https:// address of your own: a provider you added with a base URL of its own, Remote magpie, or a preset you pointed at your own server", p.ID)
			}
		}
		if p.ClientCert != "" || p.ClientKey != "" || p.ServerCA != "" {
			if !p.TakesClientCert() {
				return fmt.Errorf("%s: a client certificate or server CA is only for a provider you added with a base URL of its own, or Remote magpie", p.ID)
			}
			for _, f := range []*string{&p.ClientCert, &p.ClientKey, &p.ServerCA} {
				v, err := CertPath(*f)
				if err != nil {
					return fmt.Errorf("%s: %w", p.ID, err)
				}
				*f = v
			}
			if err := netproxy.CheckClientCert(p.ClientCert, p.ClientKey, p.ServerCA); err != nil {
				return fmt.Errorf("%s: %w", p.ID, err)
			}
		}
		if strings.Contains(p.Decide, WorkspaceID) {
			return errors.New("Bailian's decision model is asked at your workspace's host: give its workspace ID (workspace=… or the editor's Workspace ID), or pick the Token Plan")
		}
		if p.Key == "" && !keyOptional(p) && !p.IsVertex() {
			return fmt.Errorf("%s needs an API key", p.Name)
		}
	}
	f, err := read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == p.ID })
	var was *Provider
	if i >= 0 {
		was = &f.Providers[i]
	}
	p.Models, p.Delisted = goneKeptAside(p, was)
	p.PickedFrom = listedWith(p, was, picked)
	p.Delisted = delistedWith(p, was)
	p.DelistedAt = delistedAtWith(p, was)
	if was != nil {
		if p.Was == nil {
			p.Was = was.Was
		}
		if p.Gave == nil {
			p.Gave = was.Gave
		}
		if sameStored(*was, p) {
			// Save pressed on an editor left as it was: providers.json
			// would be written byte for byte as it is, and its write
			// handed the catalog to every agent again (agent.SyncCatalog),
			// seconds of CPU with many agents set up (#1962, witt-bit)
			return nil
		}
		f.Providers[i] = p
	} else {
		// a new provider under an id another had: what was recorded under
		// it until now stays that one's
		giveID(f.Providers, -1, p.ID, time.Now())
		f.Providers = append(f.Providers, p)
	}
	if err := store(f); err != nil {
		return err
	}
	if p.ID == "claude" {
		// an account's proxy picked in the editor reaches Claude Code at
		// once, not at the gateway's next look (#1807)
		syncClaudeProxyEnvNow()
	}
	return nil
}

// sameStored is whether a and b are written to providers.json alike.
func sameStored(a, b Provider) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && bytes.Equal(x, y)
}

// delistedWith is what p.Delisted is saved as: what was set aside before,
// as an editor sends none and couldn't show them to unpick, less what p
// picks again; none after Select none, or the vendor's list picked in
// place of picks (no picks saved over some).
func delistedWith(p Provider, was *Provider) []string {
	if p.ServesNone() || len(p.Models) == 0 && was != nil && len(was.Models) > 0 {
		return nil
	}
	d := p.Delisted
	if d == nil && was != nil {
		d = was.Delisted
	}
	d = slices.DeleteFunc(slices.Clone(d), func(id string) bool { return slices.Contains(p.Models, id) })
	if len(d) == 0 {
		return nil
	}
	return d
}

// goneKeptAside are p's Models and Delisted with a remote magpie's pick its
// list set aside kept aside while that list still lacks it. Another
// magpie's list is followed in the background: an editor opened before it
// dropped a routing group still held the group among its picks, and its
// Save picked it again (delistedWith), where no later fetch could tell it
// from one typed by hand, so the group stayed in this magpie's list for
// good (CryptoSarom on X). It comes back with a list that has it
// (relistPicks). A pick typed by hand was never set aside, and stays.
//
// A plugin's list is followed in the background too: the listing after a
// sign-out sets aside the picks of models gone with the account
// (plugin.OnRelisted), and an editor open meanwhile still holds them.
func goneKeptAside(p Provider, was *Provider) ([]string, []string) {
	if was == nil || len(was.Delisted) == 0 || len(p.Models) == 0 {
		return p.Models, p.Delisted
	}
	plugged := false
	if !p.IsRemoteMagpie() {
		q, err := Find(p.ID)
		if err != nil || !q.IsPlugin() {
			return p.Models, p.Delisted
		}
		plugged = true
	}
	now := liveIDs(p.ID)
	if plugged {
		now = pluginListedIDs(plugin.Cached())[p.ID]
	}
	if len(now) == 0 {
		return p.Models, p.Delisted // no list to tell by
	}
	var kept, aside []string
	for _, m := range p.Models {
		if slices.Contains(was.Delisted, m) && !now[m] {
			aside = append(aside, m)
		} else {
			kept = append(kept, m)
		}
	}
	if len(aside) == 0 {
		return p.Models, p.Delisted
	}
	d := p.Delisted
	if d == nil {
		d = slices.Clone(was.Delisted)
	}
	for _, m := range aside {
		if !slices.Contains(d, m) {
			d = append(d, m)
		}
	}
	return kept, d
}

// delistedAtWith is what p.DelistedAt is saved as: zero while some pick is
// in Models or none is set aside; else p's, or what was kept before when p
// has none, as a save of another setting keeps the wait going.
func delistedAtWith(p Provider, was *Provider) time.Time {
	if len(p.Models) > 0 || len(p.Delisted) == 0 {
		return time.Time{}
	}
	if p.DelistedAt.IsZero() && was != nil {
		return was.DelistedAt
	}
	return p.DelistedAt
}

// listedWith is what p.PickedFrom is saved as: none without picks; what was
// kept with the picks when they are the same picks; and the models listed
// now when the picks are new, or made again from the list as it is
// (picked, SavePicks), as the user picked them from that list. While
// some picks are set aside, the list is known to be short, so those listed
// when the picks were saved before are kept too: a model the user saw and
// left unpicked isn't new when the list that left it out for a while has it
// again (an Our Free Model channel not read yet when the picks were saved).
// A list short of no pick is taken as it is: what it left out and lists
// again later is new (TestClaudePicksOfEveryModelTakeOnesListedSince). A
// provider of keys saved before PickedFrom was kept is given it at its next
// Save, the same picks too, as withNewlyListed serves those picks as they
// are until it has one (TestLegacyPicksOfEveryModelGetPickedFromAtSave).
func listedWith(p Provider, was *Provider, picked bool) []string {
	if len(p.Models) == 0 {
		return nil
	}
	// the same picks, saved for something else: the list they were
	// picked from stays (picked: made just now, from the list as it is,
	// SavePicks)
	same := was != nil && slices.Equal(normalModels(was.Models), normalModels(p.Models))
	if same && !picked && was.PickedFrom != nil {
		return was.PickedFrom
	}
	from := p
	if q, err := Find(p.ID); err == nil {
		from = *q // with its account, whose list it is
	}
	if same && !picked && (from.Account != nil || p.Account != nil) {
		return was.PickedFrom // a subscription keeps the date rule
	}
	var ids []string
	for _, m := range from.Available() {
		ids = append(ids, m.ID)
	}
	if same && len(ids) == 0 {
		// no list read now says nothing of what the user saw
		return was.PickedFrom
	}
	if was != nil && len(ids) > 0 && len(delistedWith(p, was)) > 0 {
		for _, id := range was.PickedFrom {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// Add saves a provider the user just added, beside those already here: an
// id in use — the preset's, or the one its name slugs to — moves on to the
// next free one (anthropic-2), and a name in use gets the same number, so a
// second key of a vendor, or one key for another workspace, is a provider of
// its own rather than one replacing the first. It answers the id saved.
func Add(p Provider) (string, error) {
	return add(p, true)
}

func add(p Provider, once bool) (string, error) {
	p.ID = strings.ToLower(strings.TrimSpace(p.ID))
	if p.ID == "" {
		p.ID = Slug(p.Name)
	}
	if p.ID == "" {
		// a name with no Latin letters or digits in it (中转站) slugs to
		// nothing: the id is the site's instead
		p.ID = hostID(p)
	}
	// the same key on the same host with the same headers, at the same
	// addresses, is the one already here, not another: adding it twice
	// would only split its usage. One key a relay takes in both formats,
	// added once for its OpenAI API and once for its Anthropic API, is two
	// providers the user asked for (energetic_wolf_99424 on Discord: the
	// second was refused as the key already used). A copy the user asked
	// for is taken (AddCopy).
	for _, h := range All() {
		if once && h.Account == nil && sameProvider(h, normalize(p)) && servesAll(h, normalize(p)) {
			return "", fmt.Errorf("%s is already added with that key (%s); magpie provider key %s <key> changes its key", h.Name, h.ID, h.ID)
		}
	}
	p.ID, p.Name = freeID(p.ID), freeName(p.Name)
	if err := Save(p); err != nil {
		return p.ID, err
	}
	if p.Preset != "" {
		// a provider added from a partner counts for it (partner_events.go)
		CountPartner(PartnerAdded, p.Preset)
	}
	return p.ID, nil
}

// servesAll says h is asked at every address p is added with, each for the
// same API: p brings no API, and no address of one, that h lacks.
func servesAll(h, p Provider) bool {
	for _, u := range [][2]string{{h.Chat, p.Chat}, {h.Responses, p.Responses}, {h.Anthropic, p.Anthropic}, {h.Gemini, p.Gemini}} {
		if u[1] != "" && u[0] != u[1] {
			return false
		}
	}
	return true
}

// AddCopy adds p, a copy the user made of the provider from (#268), beside
// it: what the form doesn't carry — the keys, the balance token, how
// requests spread over the keys, where they fall back to — is from's where
// p leaves it out. The same key on the same host is taken, the copy being
// asked for (another model list, another endpoint). A signed-in account is
// never copied: its sign-in is the agent's.
func AddCopy(p Provider, from string) (string, error) {
	src, err := Find(from)
	if err != nil {
		return "", err
	}
	if src.Account != nil {
		return "", fmt.Errorf("%s is a signed-in account, which can't be copied", src.Name)
	}
	if p.Key == "" {
		p.Key, p.KeyName, p.KeyProtocol, p.KeyWeight, p.KeyPlan = src.Key, src.KeyName, src.KeyProtocol, src.KeyWeight, src.KeyPlan
		p.Keys = slices.Clone(src.Keys)
		p.Routing, p.Sink, p.Affinity = src.Routing, src.Sink, src.Affinity
		// the balance token belongs to the account the keys sign in to, so it
		// comes with them. A copy pasted its own key is another account
		// (zhonglin on X): inheriting from's token would ask from's account
		// and show its balance twice, the copy's own account never asked.
		if p.BalanceToken == "" {
			p.BalanceToken = src.BalanceToken
		}
		// each key's own, likewise
		if p.KeyBalanceAuth == nil {
			p.KeyBalanceAuth = maps.Clone(src.KeyBalanceAuth)
		}
		if p.KeyAccessKeys == nil {
			p.KeyAccessKeys = maps.Clone(src.KeyAccessKeys)
		}
	}
	// the access key as the copy's editor showed it: the form sends its ID
	// but never the saved Secret, which went missing from the copy (#1821)
	if p.SecretAccessKey == "" && (p.AccessKeyID == "" || p.AccessKeyID == src.AccessKeyID) {
		p.AccessKeyID, p.SecretAccessKey = src.AccessKeyID, src.SecretAccessKey
		if p.SessionToken == "" {
			p.SessionToken = src.SessionToken
		}
	}
	if p.ZhipuTeam == nil {
		p.ZhipuTeam = src.ZhipuTeam
	}
	if p.Vertex == nil && src.Vertex != nil {
		v := *src.Vertex
		p.Vertex = &v
	}
	if p.Fallback == nil {
		p.Fallback = slices.Clone(src.Fallback)
	}
	// "Only through routing groups" (Unlisted) is not from's: the copy is
	// in none of the user's routing groups, so kept for them no agent's
	// list had it (Sec_211 on X: "0-onaiproxy 副本" was missing
	// from Codex's list with its original). Its own editor ticks it again.
	if p.HiddenDrawers == nil {
		p.HiddenDrawers = slices.Clone(src.HiddenDrawers)
	}
	if p.HiddenVideomakers == nil {
		p.HiddenVideomakers = slices.Clone(src.HiddenVideomakers)
	}
	if p.HiddenAPIModels == nil {
		p.HiddenAPIModels = slices.Clone(src.HiddenAPIModels)
	}
	p.Searches = p.Searches || src.Searches
	p.Unredacted = p.Unredacted || src.Unredacted
	p.NoStandIn = p.NoStandIn || src.NoStandIn
	p.CountFree = p.CountFree || src.CountFree
	if p.Billing == "" {
		p.Billing = src.Billing
	}
	p.NativeCompaction = p.NativeCompaction || src.NativeCompaction
	if p.Socket == "" {
		p.Socket = src.Socket
	}
	p.MagpieUserAgent = p.MagpieUserAgent || src.MagpieUserAgent
	if p.Website == "" {
		p.Website = src.Website
	}
	if p.KeysURL == "" {
		p.KeysURL = src.KeysURL
	}
	return add(p, false)
}

// hostID is an id for a provider from the host it is on: api.relay.com is
// relay, and one on an IP address, or with no address, is custom.
func hostID(p Provider) string {
	for _, u := range []string{p.Chat, p.Responses, p.Anthropic, p.Gemini} {
		h := hostOf(u)
		if host, _, err := net.SplitHostPort(h); err == nil {
			h = host
		}
		if h = strings.Trim(h, "[]"); h == "" || net.ParseIP(h) != nil {
			continue
		}
		labels := strings.Split(h, ".")
		if len(labels) > 1 {
			labels = labels[:len(labels)-1] // the .com
		}
		for len(labels) > 1 && (labels[0] == "api" || labels[0] == "www") {
			labels = labels[1:]
		}
		if id := Slug(strings.Join(labels, "-")); id != "" {
			return id
		}
	}
	return "custom"
}

// freeName is name, or "name 2", "name 3"… whichever no provider is called,
// since providers are found by name as well as id.
func freeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	taken := map[string]bool{}
	for _, p := range All() {
		taken[strings.ToLower(p.Name)] = true
	}
	for n, try := 2, name; ; n++ {
		if !taken[strings.ToLower(try)] {
			return try
		}
		try = name + " " + itoa(n)
	}
}

func stored(id string) bool {
	for _, p := range storedFile().Providers {
		if p.ID == id {
			return true
		}
	}
	return false
}

func hiddenAccount(id string) bool {
	for _, p := range storedFile().Providers {
		if p.ID == id {
			return p.Hidden
		}
	}
	return false
}

func quietAccount(id string) bool {
	for _, p := range storedFile().Providers {
		if p.ID == id {
			return p.Quiet
		}
	}
	return false
}

func tuckedAccount(id string) bool {
	for _, p := range storedFile().Providers {
		if p.ID == id {
			return p.Tucked
		}
	}
	return false
}

// TuckAccount hides a removed account from the Add sheet's "Removed from
// magpie" too (on), or lists it there again (off). Tucked, it is quiet as
// well: no reminder line either (#116).
func TuckAccount(id string, on bool) error {
	f, err := read()
	if err != nil {
		return err
	}
	for i := range f.Providers {
		if f.Providers[i].ID == id && f.Providers[i].Hidden {
			f.Providers[i].Tucked = on
			if on {
				f.Providers[i].Quiet = true
			}
			return store(f)
		}
	}
	return nil
}

// QuietAccount stops reminding the user of an account they removed: its
// "Add it back" line goes, and it is offered only from the Add sheet.
func QuietAccount(id string) error {
	f, err := read()
	if err != nil {
		return err
	}
	for i := range f.Providers {
		if f.Providers[i].ID == id && f.Providers[i].Hidden {
			f.Providers[i].Quiet = true
			return store(f)
		}
	}
	return nil
}

// forgetKeptAccount marks a removed account signed out of magpie while its
// agent's own sign-in stays: Excluded leaves it out.
func forgetKeptAccount(id string) error {
	f, err := read()
	if err != nil {
		return err
	}
	for i := range f.Providers {
		if f.Providers[i].ID == id && f.Providers[i].Hidden {
			f.Providers[i].Forgot = true
			return store(f)
		}
	}
	return nil
}

// ShowAccount brings back the signed-in account of an agent the user had
// removed from magpie.
func ShowAccount(id string) error {
	f, err := read()
	if err != nil {
		return err
	}
	for i := range f.Providers {
		if f.Providers[i].ID == id && f.Providers[i].Hidden {
			f.Providers[i].Hidden, f.Providers[i].Quiet, f.Providers[i].Tucked, f.Providers[i].Forgot = false, false, false, false
			return store(f)
		}
	}
	return nil
}

// Delete removes a provider. An account, a built-in's or a plugin's, is
// only hidden from magpie (its accounts and model picks kept, shown again
// from Hidden or by signing in); signing out is each account's Remove.
func Delete(id string) error {
	f, err := read()
	if err != nil {
		return err
	}
	if _, ok := find(Accounts(), id); ok {
		for i := range f.Providers {
			if f.Providers[i].ID == id {
				f.Providers[i].Hidden = true
				return store(f)
			}
		}
		f.Providers = append(f.Providers, Provider{ID: id, Hidden: true})
		return store(f)
	}
	keep := f.Providers[:0]
	found := false
	for _, p := range f.Providers {
		if p.ID == id {
			found = true
			// its calls stay its own, not a provider's added later under
			// its id (cybercaius on Discord)
			f.Deleted = append(f.Deleted, Deleted{ID: p.ID, Name: p.Name, Icon: p.Icon, At: time.Now(), Was: slices.Clone(p.Was), Gave: slices.Clone(p.Gave)})
			continue
		}
		keep = append(keep, p)
	}
	if !found {
		return fmt.Errorf("no provider %q", id)
	}
	f.Providers = keep
	if err := store(f); err != nil {
		return err
	}
	// its StepFun, Qwen AI platform and Baidu Cloud console sign-ins go
	// with it, not to a provider added later under the same id
	if err := forgetStepFun(id); err != nil {
		return err
	}
	if err := forgetQianwen(id); err != nil {
		return err
	}
	return forgetQianfan(id)
}
