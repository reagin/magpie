// Package settings keeps the few preferences the desktop app has: which
// palette to paint with, which language to speak, how the agents are
// arranged. Everything else magpie knows is derived from the agents' own
// files.
//
// The file is ~/.config/magpie/settings.json; a missing file means "follow
// the system" for both.
package settings

import (
	"slices"

	"github.com/yetone/magpie/internal/privacy/redact"
)

// Settings is what the user chose. "" and "system" both mean "follow the OS".
type Settings struct {
	Theme string `json:"theme,omitempty"` // system | light | dark
	// Colorblind switches chart series (--c1…--c7) to an Okabe–Ito palette
	// and gives each quota curve window, and its legend key, a dash of its
	// own (#2073).
	Colorblind bool `json:"colorblind,omitempty"`
	// ReduceMotion stills magpie's animations as the system's Reduce
	// Motion does, for a computer or phone that the moving Routing page
	// keeps busy (#3813).
	ReduceMotion bool `json:"reduceMotion,omitempty"`
	// NoBird keeps magpie's bird off the loading skeletons and the
	// Plugins page's README, for a small server where its watch for them
	// is work enough to matter (Yayoi_no_yume on X). Off means shown.
	NoBird bool `json:"noBird,omitempty"`
	// NoSavings keeps what the routing groups saved off the window's
	// sidebar, the tray panel and the Routing groups page (chen on
	// Discord, 12-04, who runs the web GUI and found the cards in the
	// way): Settings › General's Routing savings. Off means shown, as
	// magpie opens (52346d8107). Turned off, then on, it brings back the
	// small cards, the page's panel and the groups' lines too
	// (NoSavingsCard, NoSavingsPanel, NoGroupSavings).
	NoSavings bool `json:"noSavings,omitempty"`
	// NoSavingsCard keeps the small cards of it, the sidebar's and the
	// tray panel's line, away and leaves the Routing groups page's panel
	// as it is: a small card's × (chen, 12-05, who closed the sidebar's
	// and wanted the page's kept). Set by /api/settings/savings only;
	// Routing savings turned On clears it. Before it, the × set
	// NoSavings, and a settings.json from then keeps both away.
	NoSavingsCard bool `json:"noSavingsCard,omitempty"`
	// NoSavingsPanel keeps the Routing groups page's panel of it away and
	// leaves the small cards as they are: the panel's Hide (chen, 12-06,
	// who wanted the page's panel gone on its own). Set by
	// /api/settings/savings only; Routing savings turned On clears it, as
	// it does NoSavingsCard.
	NoSavingsPanel bool `json:"noSavingsPanel,omitempty"`
	// NoGroupSavings keeps the line under each routing group's Tokens row,
	// what the group's last 7 days saved, away and leaves the panel and
	// the small cards as they are: the line's right-click Hide this line,
	// or Settings › General › Advanced (chen, 12-07, who wanted the line
	// gone and the panel kept). Set by /api/settings/savings only, and
	// on its own; Routing savings Off hides the line too, and On clears
	// it with the others: On shows everything Off hid (OnurBennm on X).
	NoGroupSavings bool `json:"noGroupSavings,omitempty"`
	// NoGroupTokens keeps the Tokens row of every routing group's card
	// away, the plan bars kept: the row's right-click Hide this line, or
	// Settings › General › Advanced (chen on Discord, 12-09). Set by
	// /api/settings/group-tokens only; a save of the Settings page never
	// changes it. Off means shown, as magpie opens.
	NoGroupTokens bool `json:"noGroupTokens,omitempty"`
	// Contrast is Increase contrast, as the system's: darker text, edges
	// that read at 3:1 and plainer selection, for low vision
	// (usrname1833 on Discord). "" follows the system's
	// prefers-contrast, ContrastMore turns it on, ContrastNormal off.
	Contrast string `json:"contrast,omitempty"`
	// Accent is the colour picked for magpie's buttons, links and
	// selection, as #rrggbb; "" keeps magpie's own (CHENGJIAHEGOXIS on
	// X). Each theme draws it as dark or light as its text needs.
	Accent string `json:"accent,omitempty"`
	// Wallpaper is when the picture behind the window's pages was saved,
	// in Unix milliseconds, 0 for none. The picture itself is the file
	// WallpaperPath, set and removed on its own route.
	Wallpaper int64 `json:"wallpaper,omitempty"`
	// WallpaperShow is how much of that picture shows through the page,
	// in percent (mirror960896 on X): 0 is magpie's own, else
	// WallpaperShowMin to WallpaperShowMax. Set on the picture's route.
	WallpaperShow int    `json:"wallpaperShow,omitempty"`
	Lang          string `json:"lang,omitempty"` // system | en | zh
	Tray          string `json:"tray,omitempty"` // what clicking the tray icon opens: panel | window
	// PanelShortcut is the key combination that opens the tray's quick
	// panel from any app (ben hanks on Discord), as Wails names it
	// ("Cmd+Shift+M"); "" is none, the default, so nothing clashes until
	// the user records one. This computer's own (KeepOwn): a Mac's Cmd is
	// another keyboard's Win key, and what is free differs per computer.
	PanelShortcut string `json:"panelShortcut,omitempty"`
	// SessionTerminal is the terminal that opens a resumed session or an
	// agent: a Mac app by bundle id, on Windows wt, pwsh or powershell, on
	// Linux the terminal's program. "" and "system" are the system's (a
	// Mac's .command file association). This computer's own (KeepOwn):
	// another computer may not have that terminal.
	SessionTerminal string `json:"sessionTerminal,omitempty"`
	// Currency is what a cost — the Usage page's, the tray panel's, the
	// TUI's and the CLI's — is shown converted to: usd (its native
	// currency, list prices being in dollars) or cny, at a live exchange
	// rate (see internal/provider/fx). A vendor's own balance, already in its own
	// currency (a Chinese relay's ¥), is never touched by this. "provider"
	// shows each provider's costs in the currency it prices in (yuan for
	// one that sells in China's, provider.PricesInYuan; dollars for the
	// rest), and a sum of several providers' in TotalCurrency (CostIn,
	// TotalCostIn; onkashiko on X).
	Currency string `json:"currency,omitempty"`
	// TotalCurrency is what a sum of several providers' costs — a total, an
	// agent's, a chart's — is shown in when Currency is "provider": usd or
	// cny, "" being usd. It means nothing with another Currency.
	TotalCurrency string `json:"totalCurrency,omitempty"`
	// TrayCurrency is what the menu bar's and the tray tooltip's cost of
	// magpie's totals is in: usd or cny, "" following the totals'
	// (TrayCostIn; onkashiko on X, who wanted the bar and the totals set
	// apart). Every sum is still made in dollars and changed once.
	TrayCurrency string `json:"trayCurrency,omitempty"`
	// ChineseUnits shortens a large count in 万 and 亿 when magpie speaks
	// Chinese (8000 万 rather than 80M); otherwise it is in K, M and B, as
	// prices per million tokens and context windows (200K, 1M) are, in
	// Chinese too (#740). It means nothing in English. It replaces
	// westernUnits, which asked for K/M/B: what that chose is now the
	// default, so an old file's is left unread.
	ChineseUnits bool `json:"chineseUnits,omitempty"`
	// InUncached keeps the Requests list's In at the vendor's own input,
	// what the prompt cache neither read nor wrote, also where a narrow
	// window leaves the cache columns out and In otherwise says the whole
	// prompt (01e13f0e0; JonahFu on X, who wanted In as it was).
	InUncached bool `json:"inUncached,omitempty"`
	// CardHide is what the allowance cards leave off a window's reset line
	// (Yi_timeL on X, who found them cluttered): "pace" its Pace number,
	// "whole" the whole-window estimate, "cost" that estimate's API price,
	// "resets" the card's row of resets ("↺ 2 resets · until …", and
	// Claude's line pointing to claude.ai's), which Yi_timeL asked to hide
	// too. That one goes wherever an allowance is shown (the Usage page,
	// the tray panel, Providers' account meters, the TUI); Settings' Auto-use
	// resets still lists them, and the expiry notice (ResetReminder) still
	// comes. The reset time always stays. Empty, every one is shown.
	CardHide []string `json:"cardHide,omitempty"`
	// DayStart is the hour a day starts at in usage: 0 is midnight, and 1 to
	// 6 count the small hours before it with the day before (ssharpcc on X,
	// who codes past 1am). The Usage page, its daily cards and the gateway
	// keys' daily and calendar caps cut their days there.
	DayStart int `json:"dayStart,omitempty"`
	// TimeZone is the IANA zone ("Asia/Shanghai") this magpie's days and
	// times are in, in place of the system's (JackyFill on X: a magpie on a
	// server and one on the desk, read on one scale). Empty follows the
	// system. See Location.
	TimeZone string `json:"timeZone,omitempty"`
	// ClockZones are the IANA zones the times of day were typed in, by
	// the setting they are kept for (ClockCheckin, ClockBarkDaily,
	// ClockCodexWarm, ClockClaudeWarm, ClockCodexWarmOf): the browser's,
	// sent with the Settings page's save. magpie in a UTC container keeps
	// a check-in its user set to 09:00 in UTC+8 at 09:00 there
	// (plugins#1346). One with none, every one set before zones were
	// kept, set from the CLI, or set where the browser's clock is this
	// computer's, is on this computer's clock (ClockIn).
	ClockZones map[string]string `json:"clockZones,omitempty"`
	// Dock keeps magpie in the Mac's Dock as well as the menu bar, for a
	// menu bar too full to show its icon.
	Dock bool `json:"dock,omitempty"`
	// DockWindow is the With window choice: magpie is in the Dock, and so
	// in Command-Tab, only while its window is open. It is what magpie
	// does with neither Dock nor DockNever set (ShouguangCao on X: the
	// window was out of Command-Tab, so going back to it to paste a key
	// copied elsewhere took the menu bar), so it is still written for an
	// older magpie reading the file, which took none for Hide.
	DockWindow bool `json:"dockWindow,omitempty"`
	// DockNever keeps magpie out of the Dock and Command-Tab even while
	// its window is open, the Hide choice. Dock wins over it.
	DockNever bool `json:"dockNever,omitempty"`
	// DockSettled says this file's Dock choice is read with With window as
	// the default. A file written before that (v0.1.2060) has none, and
	// Hide was its default, stored as nothing: a user who chose Hide can't
	// be told from one who never chose, so such a file with no choice is
	// read as Hide (settleDock), never moved into the Dock by the new
	// default. A new install, with no file, is settled from the start.
	// Every save writes it.
	DockSettled bool `json:"dockSettled,omitempty"`
	// OpenInTray is Settings › General › Advanced › Show window when
	// magpie opens, Off: a plain open of magpie (the Finder, the Dock, the
	// Start menu, a desktop entry, another app's updater relaunching it)
	// shows the tray or menu bar icon alone, as a start at login does
	// (Alex on Discord, a third-party updater's relaunch). Opening magpie
	// again while it runs, or its icon, still shows the window. Off by
	// default, so the window comes up as it always has. Set by
	// /api/settings/open-window only; this computer's own (KeepOwn).
	OpenInTray bool `json:"openInTray,omitempty"`
	// Proxy for magpie's own requests to vendors: "" follows the
	// environment and then the system, "direct" uses none, anything else
	// is the proxy (http://, https:// or socks5://; host:port means http).
	Proxy string `json:"proxy,omitempty"`
	// ProxyCustom is the last proxy of the user's own Proxy held, kept
	// while Proxy is "" or "direct" so that choosing Custom again in
	// Settings brings back the address and login typed (Zane on Discord).
	// Save sets it from Proxy, and it is stored as Proxy is. This
	// computer's own (KeepOwn), as Proxy is.
	ProxyCustom string `json:"proxyCustom,omitempty"`
	// PluginProxy is the proxy magpie downloads plugins through: the
	// plugins list, npm's registry, GitHub, the plugins repo's dist
	// branch, Bun's own download, and bun add, update and git clone
	// (JonahFu on X: GitHub needs a proxy where the vendors don't). ""
	// follows Proxy, as every download did before; "direct" uses none;
	// anything else is the proxy, as Proxy takes it. A plugin's requests
	// to its vendor are API requests and follow Proxy (and the
	// provider's or account's own), never this. This computer's own
	// (KeepOwn), as Proxy is.
	PluginProxy string `json:"pluginProxy,omitempty"`
	// PluginProxyCustom is PluginProxy's ProxyCustom.
	PluginProxyCustom string `json:"pluginProxyCustom,omitempty"`
	// UpdateProxy is the proxy magpie's own update goes through: the
	// update feed, the release notes and the release's file (moonlityu on
	// X: models direct, updates through a proxy). "" follows Proxy, as
	// updates always did; "direct" uses none; anything else is the proxy,
	// as Proxy takes it. A proxy given to one `magpie update --proxy` run
	// comes first. This computer's own (KeepOwn), as Proxy is.
	UpdateProxy string `json:"updateProxy,omitempty"`
	// UpdateProxyCustom is UpdateProxy's ProxyCustom.
	UpdateProxyCustom string `json:"updateProxyCustom,omitempty"`
	// UpdateSource is where magpie's update is read and downloaded from
	// (RootSir and Sakugar_ on X: usemagpie.ai's download is slow, or
	// github.com is the one that works). "" is automatic: usemagpie.ai,
	// then GitHub when it can't be reached; UpdateSourceSite never goes to
	// GitHub; UpdateSourceGitHub never to usemagpie.ai, on every channel
	// (Stable's and Daily's pick read from the copy GitHub keeps, coldin04
	// on X). The release is held to its signature whichever source gave
	// it. This computer's own (KeepOwn).
	UpdateSource string `json:"updateSource,omitempty"`
	// UpdateHook is an address magpie POSTs to in a container, where it
	// can't replace itself, to have the container updated to a newer
	// version: Watchtower's /v1/update, a Portainer or Dokploy redeploy
	// webhook, or a script of the user's own that pulls the image and
	// recreates the container (Sunwuyuan on Discord). The body is
	// {"version", "current", "image"} (update.CallHook), with
	// UpdateHookToken as a Bearer token when one is set. Both are secrets
	// (a redeploy webhook's path is its key): the Settings page is told
	// only the address's host and that a token is set, neither is logged,
	// and both are this computer's own (KeepOwn), never in a backup or a
	// sync. MAGPIE_UPDATE_HOOK and MAGPIE_UPDATE_HOOK_TOKEN stand in for
	// them when the address is unset (update.UpdateHook).
	UpdateHook      string `json:"updateHook,omitempty"`
	UpdateHookToken string `json:"updateHookToken,omitempty"`
	// Proxies are the proxies kept by name (NamedProxy); a proxy choice
	// "@"+id anywhere (Proxy, PluginProxy, a provider's, a key's, an
	// account's) uses one. This computer's own (KeepOwn).
	Proxies []NamedProxy `json:"proxies,omitempty"`
	// ProxyNames remembers each saved proxy's name by id, so a choice that
	// outlives its proxy can still say which one it was. This computer's own.
	ProxyNames map[string]string `json:"proxyNames,omitempty"`
	OTel       OTel              `json:"otel,omitempty"`
	// GitHubToken is a GitHub token the library's requests to GitHub's
	// API carry, raising its rate limit from 60 requests an hour to 5,000.
	// It is a secret: the Settings page is told only a masked one, and a
	// backup or sync without keys leaves it out, as it does LANKey.
	GitHubToken string `json:"githubToken,omitempty"`
	// Redact keeps secrets in what agents send (API keys, private keys,
	// tokens, passwords) from the vendors behind magpie: they go as
	// placeholders, and come back as they were. RedactPersonal does the same
	// for emails, phone numbers and ID and bank card numbers, and
	// RedactWords for the user's own words. RedactRules are the user's own
	// rules for secrets magpie's don't know (a gateway's oc_sk_… key), a
	// prefix or a pattern each, masked with the secrets while Redact is on.
	// RedactKinds turns the other kinds of personal data on or off one by
	// one, by redact.Categories' ids (ssn, ip, home…), under
	// RedactPersonal: only the user's choices, a kind not in it is as its
	// category's On says. RedactModel has a local model (internal/privacy/pii) find
	// what the rules can't as well, a name or an address in free text,
	// under Redact and RedactPersonal; it is this computer's own, as the
	// model is downloaded on it. RedactShape sends a key as a made-up key
	// of its own form (sk_… as another sk_…) instead of a placeholder
	// (redact.Options.Shape; Charles Cao on X). RedactModelName is the
	// local model picked (pii.PrivacyFilter, pii.AstrLinkGuard); "" for
	// none picked, which pii.Choose reads. It is this computer's, as
	// RedactModel is. RedactModelScore is each model's threshold the user
	// set, by its id: masking drops what the model is less sure of (an
	// AstrLink Guard user on X found 0.85 to 0.95 right for it). A model
	// not in it has its own default (pii.Model.MinScore); this
	// computer's too. RedactModelOff is the user turning the model off
	// (Settings → Privacy's Off, a download cancelled, the model deleted):
	// since 2026-10-28 it is on by default (masking.ModelWanted), and
	// RedactModel says the user turned it on. RedactModelAuto says the
	// default downloaded AstrLink Guard: a user who had a model on disk
	// with RedactModel off before then had turned it off, and this one
	// hasn't.
	Redact           bool               `json:"redact,omitempty"`
	RedactModelScore map[string]float64 `json:"redactModelScore,omitempty"`
	RedactShape      bool               `json:"redactShape,omitempty"`
	RedactModel      bool               `json:"redactModel,omitempty"`
	RedactModelName  string             `json:"redactModelName,omitempty"`
	RedactModelOff   bool               `json:"redactModelOff,omitempty"`
	RedactModelAuto  bool               `json:"redactModelAuto,omitempty"`
	// RedactModelDir is the folder the local models are downloaded into
	// (pii.Root), an absolute path on this computer, so a sync never
	// carries it; "" is magpie's cache, as before (MetalHqa on X: the
	// models filled his C: drive).
	RedactModelDir string `json:"redactModelDir,omitempty"`
	// RedactModelDevice is where Privacy Filter runs (pii.Devices): ""
	// is pf-serve's own pick, "cpu" the CPU, else a GPU by its ggml id
	// ("Vulkan1"; gunmu0721 on X: it filled the small card his display
	// is on and lagged). This computer's, as its GPUs are.
	RedactModelDevice string          `json:"redactModelDevice,omitempty"`
	RedactPersonal    bool            `json:"redactPersonal,omitempty"`
	RedactKinds       map[string]bool `json:"redactKinds,omitempty"`
	RedactWords       []string        `json:"redactWords,omitempty"`
	// RedactWordsAnyCase matches RedactWords in any case (ZoeCats on
	// Discord); off, the default, a word is matched as written.
	RedactWordsAnyCase bool `json:"redactWordsAnyCase,omitempty"`
	// RedactWordsWhole matches RedactWords only as whole words (acmilan_
	// on Discord); off, the default, a word is found inside longer ones too.
	RedactWordsWhole bool          `json:"redactWordsWhole,omitempty"`
	RedactRules      []redact.Rule `json:"redactRules,omitempty"`
	// RedactActions is what is done with a value of a kind (redact.Hit's
	// Kind: API_KEY, EMAIL, a rule's own…) other than masking it, where
	// the user chose: redact.Warn sends it as written and records it,
	// redact.Block holds the request back. RedactAllow are values sent
	// as written whatever finds them, each whole, in any case (#1977).
	RedactActions map[string]string `json:"redactActions,omitempty"`
	RedactAllow   []string          `json:"redactAllow,omitempty"`
	// RedactRouteTo is the model an agent's request goes to, as written,
	// when masking would change it (jessyoungyu on X: 「百度这家公司怎么样」
	// reached a cloud model as a placeholder): "" masks it as before. Only
	// a model whose every route the user set to go unmasked counts
	// (provider.SkipsRedaction, the gateway's unredactedRoute), judged on
	// each request; one that isn't now is as unset, masked.
	RedactRouteTo string `json:"redactRouteTo,omitempty"`
	// LAN shares the gateway on the local network; remote callers must use
	// named caller keys. LANKey is retained for older Magpie versions.
	// LAN is this computer's own (KeepOwn; Lullaby on Discord: sharing
	// turned on at home came on at work too). LANKey and LANKeyID name the
	// default key, which rides the synced gateway-key store, so they follow
	// the folder: turned on on another computer, sharing there takes up the
	// same key.
	LAN    bool   `json:"lan,omitempty"`
	LANKey string `json:"lanKey,omitempty"`
	// CORSOrigins are the web pages (scheme://host[:port]) and browser
	// extensions (chrome-extension://<id>, moz-extension://<uuid>,
	// safari-web-extension://<uuid>) whose scripts may call the gateway
	// from a browser (#1051): a preflight from one is
	// answered, and its calls carry the CORS headers that let it read the
	// reply, each with an enabled gateway key. None by default: a page
	// gets no CORS headers, as before.
	CORSOrigins []string `json:"corsOrigins,omitempty"`
	// AllowIPs are the addresses (IPs and CIDR ranges) other computers may
	// reach the gateway from at all (lc on Discord); any other is refused
	// 403 even with a gateway key. None: every address, as before. This
	// computer is always let in. MAGPIE_ALLOW_IPS, where set, is used in
	// its place (gateway.AllowIPs). This computer's own (KeepOwn), as LAN
	// is: the addresses are of the network this computer is on.
	AllowIPs []string `json:"allowIPs,omitempty"`
	// MTLS has other computers show a client certificate magpie issued
	// (`magpie mtls`, Settings → Network and sharing) before anything is
	// answered (hhdaxia on X, #5596): the gateway and magpie web's page
	// are served over TLS with magpie's own CA, and a remote request
	// without a good certificate is refused. This computer's own
	// (KeepOwn), as LAN is.
	MTLS bool `json:"mtls,omitempty"`
	// HTTPS serves the gateway and magpie web's page to other computers
	// over https:// (zhangly1 on X: Claude on another computer on the LAN
	// needed https), with the certificate imported in Settings (kept in
	// <dir>/https) or else one magpie's own CA signs for this computer's
	// names and addresses (gateway.ServedCert). This computer may still
	// call plain http://. This computer's own (KeepOwn), as LAN is.
	HTTPS bool `json:"https,omitempty"`
	// FetchPrivate are the private hosts and ranges (a name, name:port, an
	// IP or a CIDR range) magpie may download a URL from that it didn't
	// choose itself: an image or video a request names or a vendor answers
	// with, or a page web_fetch reads. None by default: such a URL is
	// downloaded from public addresses only, whoever sent the request and
	// from wherever (gateway.publicClient). In settings.json only; it names
	// this computer's own network, so it isn't synced (KeepOwn).
	FetchPrivate []string `json:"fetchPrivate,omitempty"`
	// RouterNote is what this computer's MCP router says of itself to the
	// agents that connect to it (packinggoodsllc_07668 on Discord: two
	// magpies, one in China and one in Los Angeles, serve the same tools,
	// and an agent fetching Google should pick the one in Los Angeles):
	// in its initialize instructions, its serverInfo title, and before each
	// tool's description (gateway.hubWhere). "" is this computer's name, said
	// only to an agent on another computer. This computer's own (KeepOwn).
	RouterNote string `json:"routerNote,omitempty"`
	// RouterAllTools gives every agent the router's tools whole. Off, an
	// agent that doesn't search its MCP tools itself and is given more
	// than a few is given two in their place, one that finds a tool and
	// one that runs it (gateway.hubOnDemand; ArvinCharl on X: the tools
	// filled the context). This computer's own (KeepOwn).
	RouterAllTools bool `json:"routerAllTools,omitempty"`
	// RouterNoCode takes the router's code mode away: on by default, every
	// agent given the router is also given run_code, which runs a script
	// that calls its tools and gives back only what the script returns
	// (gateway.hubCodeOn). This computer's own (KeepOwn).
	RouterNoCode bool `json:"routerNoCode,omitempty"`
	// MCPTelemetry lets the MCP servers magpie starts, or writes into an
	// agent's config, report usage to their makers. Off by default, each
	// is started with DO_NOT_TRACK=1 and the opt-out its maker documents
	// (library.noTrack). This computer's own (KeepOwn).
	MCPTelemetry bool `json:"mcpTelemetry,omitempty"`
	// Name is what this magpie is called, said in its web page's browser
	// tab as "<name> · magpie", to tell several deployed ones apart
	// (starballl on X). "" is MAGPIE_NAME, else none (InstanceName). This
	// computer's own (KeepOwn): each magpie is named on its own.
	Name string `json:"name,omitempty"`
	// Port is the gateway's port on this computer, 0 for DefaultPort.
	// MAGPIE_ADDR, where it is set, comes first (GatewayAddr).
	Port int `json:"port,omitempty"`
	// LANKeyID remembers the default named key created when sharing is enabled.
	LANKeyID string `json:"lanKeyId,omitempty"`
	// ShowRequestText is Show request content turned on by the admin. Off,
	// the default, the gateway keeps no request's text or bodies in memory,
	// and the admin page shows none of what requests said: a shared
	// gateway's users' prompts aren't the admin's to read unless the admin
	// chose to (gateway/request_text.go). The request archive is apart
	// from it.
	ShowRequestText bool `json:"showRequestText,omitempty"`
	// RequestArchive keeps each call the gateway serves — its headers and
	// bodies both ways, secrets taken out — in the S3 bucket (or Azure Blob container) sync keeps
	// its backup in (gateway/archive.go), for looking into a request later.
	RequestArchive bool `json:"requestArchive,omitempty"`
	// RequestArchiveMaxMB is how much of each body the archive keeps, in
	// MiB: 0 for 32, at most 1024 (#447)
	RequestArchiveMaxMB int `json:"requestArchiveMaxMB,omitempty"`
	// RequestArchiveMB is how large the archive grows in the bucket before
	// its oldest calls are removed, in MiB: 0 for 1024. Sync carries it, as
	// every computer writes to the one bucket.
	RequestArchiveMB int `json:"requestArchiveMB,omitempty"`
	// RequestArchiveLocal keeps the request archive on this computer's disk,
	// in magpie's folder (gateway/archive_local.go), while sync has no S3
	// bucket for it (CyberCaius on Discord). Its own switch, separate from
	// RequestArchive, which sync carries to every computer: this computer's
	// own (KeepOwn), so a request body is written to a disk only where the
	// user turned it on.
	RequestArchiveLocal bool `json:"requestArchiveLocal,omitempty"`
	// RequestArchiveLocalMB is how large the archive on this computer grows
	// before its oldest calls are removed, in MiB: 0 for 1024. In
	// settings.json only; this computer's own (KeepOwn).
	RequestArchiveLocalMB int `json:"requestArchiveLocalMB,omitempty"`
	// GatewayConversations is local, opt-in recording of session traffic.
	// Only SetGatewayConversations changes it; other saves keep local consent.
	GatewayConversations bool `json:"gatewayConversations,omitempty"`
	// GatewayKeepDays is how many days recorded gateway conversations are
	// kept: 0 for GatewayKeepDaysDefault, -1 for ever (wangdepan on X).
	// GatewayKeepMB is how much of the disk they may take, in MiB: 0 for
	// GatewayKeepMBDefault, -1 for no limit. Both are this computer's own
	// (KeepOwn), as the recording is (GatewayKeep, GatewayKeepBytes).
	GatewayKeepDays int `json:"gatewayKeepDays,omitempty"`
	GatewayKeepMB   int `json:"gatewayKeepMB,omitempty"`
	// SessionReads is which agents' own session files magpie may read
	// (RustCats on X: a first open listed every agent's history unasked).
	// Nil is not settled yet (sessions.SettleReads decides it once). Only
	// SetSessionReads changes it; other saves keep what the file holds,
	// and it is this computer's own (KeepOwn): its agents and their files
	// are this computer's.
	SessionReads *SessionReads `json:"sessionReads,omitempty"`
	// CodexWarmup starts a ChatGPT account's next window as soon as the
	// last one resets, with one tiny request, so it counts from then (a
	// Codex window starts at its first use): "" off, "week" the weekly
	// window, "all" the 5-hour one too.
	CodexWarmup string `json:"codexWarmup,omitempty"`
	// ClaudeWarmup is CodexWarmup for the Claude accounts, the request
	// sent through Claude Code.
	ClaudeWarmup string `json:"claudeWarmup,omitempty"`
	// There is no AgyWarmup: magpie sends the agy CLI (Antigravity) no
	// request only to start a window (xuanwo on X), and a saved
	// "agyWarmup" is left unread and dropped at the next save.

	// CodexWarmAt starts each ChatGPT account's 5-hour window at a time of
	// day of the user's choosing, "15:04" in the zone it was set in
	// (ClockIn of ClockCodexWarm), with the same tiny
	// request: an account whose 5-hour window isn't running then gets one,
	// so the windows line up with the day (06:00 gives three by 21:00, where
	// the first use at 9 gives two by the end of it); "" off. It works
	// with CodexWarmup or without it. ClaudeWarmAt is the Claude accounts'.
	// Each is CodexWarmAts' (ClaudeWarmAts') first, all a magpie before
	// them read: a file with it and no list has that one time, and it is
	// kept written for an older magpie to go on starting the day's first.
	CodexWarmAt  string `json:"codexWarmAt,omitempty"`
	ClaudeWarmAt string `json:"claudeWarmAt,omitempty"`
	// CodexWarmAts are the times of day CodexWarmAt's start is made at,
	// each once a day, earliest first: 09:00, 15:05 and 19:10 start a
	// window at each, where it isn't running (#1260); none when empty.
	// ClaudeWarmAts is the Claude accounts'.
	CodexWarmAts  []string `json:"codexWarmAts,omitempty"`
	ClaudeWarmAts []string `json:"claudeWarmAts,omitempty"`
	// CodexWarmAtOf is a ChatGPT account's own time of day for that, by
	// its name in lower case, "off" for none: two accounts started hours
	// apart take over from one another, where at one time they run out
	// together (#957). An account not in it has CodexWarmAt.
	CodexWarmAtOf map[string]string `json:"codexWarmAtOf,omitempty"`
	// CodexAutoReset are the ChatGPT accounts (lower-case) that spend one
	// of their rate-limit resets by themselves once their weekly window is
	// used up and no other account can take the request: at most one a
	// week each (see provider.AutoUseCodexReset); and one about to run out
	// unused CodexResetLead before it does, or at once when the account is
	// held up past then (provider.SpendExpiringCodexResets).
	CodexAutoReset []string `json:"codexAutoReset,omitempty"`
	// CodexAutoResetOnly narrows an account in CodexAutoReset to one of
	// those two times (#2078, alanwalk: Codex's own resets come often, so
	// a week used up is worth waiting out, while a card about to run out
	// isn't): "week" for its week used up only, "expiring" for the one
	// about to run out only. An account not in it uses one at both, as
	// every account did before the two were split.
	CodexAutoResetOnly map[string]string `json:"codexAutoResetOnly,omitempty"`
	// CodexResetLead is how many minutes before a reset about to run out
	// unused an account with CodexAutoReset's "expiring" spends it (the
	// owner, 10-30: 把提前用卡的时间做成可配置的): from CodexResetLeadLeast
	// to CodexResetLeadMost, 0 for CodexResetLeadDefault. Earlier loses
	// what the windows have left then (#718), so the default is late.
	// One for every account: whether an account spends one is its own
	// say, how early is the same trade for each. Read through
	// ResetLead, which takes a value out of range for the default.
	CodexResetLead int `json:"codexResetLead,omitempty"`
	// CodexResetDaysLeast and CodexResetDaysMost are the days a Codex
	// reset may have left before it runs out for it to be used by itself,
	// at either time (shangyuan0818 on X: 0 to 7, only the cards about to
	// go spent when the week runs out): at least the first, at most the
	// second, 0 for no bound. Days are 24 hours from now on the wall
	// clock, not calendar days, so the zone the computer is in changes
	// nothing. A reset that never runs out has no days left to count and
	// is in range only with no most. Used by hand, any reset goes. Read
	// through ResetDays.
	CodexResetDaysLeast int `json:"codexResetDaysLeast,omitempty"`
	CodexResetDaysMost  int `json:"codexResetDaysMost,omitempty"`
	// CodexResetWait is how many hours before a used-up week renews by
	// itself no reset is spent for it (Steve055s on X: 重置前24h阻止自动使用
	// 重置卡): the week comes back soon anyway, and a reset spent then is
	// mostly wasted. Unless the reset that would be spent runs out by the
	// renewal too, which costs nothing to spend now. It holds every route
	// of the week's case (AutoUseCodexReset), never the one about to run
	// out, nor one used by hand. 0, the default, is never: holding one
	// back leaves the requests refused, or on the account's credits, until
	// the week renews, which nobody who turned the week's case on asked
	// for. From 1 to CodexResetWaitMost; read through ResetWait.
	CodexResetWait int `json:"codexResetWait,omitempty"`
	// CodexNoCredits are the ChatGPT accounts (lower-case) that don't
	// spend their credits: once a usage window is used up, routing holds
	// the account as used up and goes on to the user's other accounts,
	// groups and fallbacks, where by default the vendor answers on its
	// credits (see provider.CodexCredits).
	CodexNoCredits []string `json:"codexNoCredits,omitempty"`
	// CodexCreditsLast are the ChatGPT accounts (lower-case) that spend
	// their credits only after everything else: once a usage window is
	// used up, routing tries the account after every account, key and
	// fallback not on its credits, instead of in its place. Not one of
	// CodexNoCredits: an account set not to spend them is held.
	CodexCreditsLast []string `json:"codexCreditsLast,omitempty"`
	// CodexCreditsFirst are the ChatGPT accounts (lower-case) that spend
	// their credits before routing moves to another account: a window used
	// up doesn't send requests or Codex's sign-in elsewhere while the
	// account goes on on its credits (jojonas_xyz on X). Not one of
	// CodexNoCredits nor CodexCreditsLast.
	CodexCreditsFirst []string `json:"codexCreditsFirst,omitempty"`
	// WorkBuddyCheckin presses WorkBuddy's daily check-in (签到) for each
	// signed-in WorkBuddy (China) account once a Beijing day, claiming the
	// credits it gives while its event runs.
	WorkBuddyCheckin bool `json:"workbuddyCheckin,omitempty"`
	// TraeCheckin presses Trae CN's daily check-in (每日签到) for each
	// signed-in Trae CN account (its plugin's) once a Beijing day, claiming
	// the credits it gives.
	TraeCheckin bool `json:"traeCheckin,omitempty"`
	// MiniMaxCheckin presses MiniMax Code's daily check-in (签到) for each
	// signed-in MiniMax Code (China) account (its plugin's) once a Beijing
	// day, claiming the credits it gives (#811).
	MiniMaxCheckin bool `json:"minimaxCheckin,omitempty"`
	// QoderCheckin claims Qoder's daily credits for each signed-in Qoder
	// and Qoder CN account (its plugin's) once a Beijing day (ARNO on
	// Discord).
	QoderCheckin bool `json:"qoderCheckin,omitempty"`
	// PluginCheckins turns a plugin's own daily check-in (auth.checkin)
	// on or off, by the plugin's provider id; one not set follows its
	// vendor's switch above, which the plugin took over, else is off.
	PluginCheckins map[string]bool `json:"pluginCheckins,omitempty"`
	// PluginOptions are the user's values of the switches plugins declare
	// for their providers (auth.options, #2038): provider id → the
	// option's key → on. A key not here takes the plugin's default.
	PluginOptions map[string]map[string]bool `json:"pluginOptions,omitempty"`
	// CheckinOff are the accounts left out of their vendor's daily
	// check-in while it is on (#1902), each by its entry in the vendor's
	// check-in file: "<site or provider>|<account id>" ("workbuddy|<uid>",
	// "trae-cn|<uid>", a plugin's "<provider>|<sign-in key>", e.g.
	// "autoclaw|autoclaw#x1y2z3"; before plugins#254 a plugin's was
	// "<provider>|<display name>", which provider.adoptLegacyPluginCheckins
	// carries over).
	CheckinOff []string `json:"checkinOff,omitempty"`
	// CheckinAt is the time of day ("15:04"), in the zone it was set in
	// (ClockIn of ClockCheckin), every daily check-in,
	// built-in and plugin, waits for before it asks for the vendor's day
	// (times_ang on X: 可以调整自动签到的时间吗); "" asks as the day turns,
	// as before. It holds the day's first ask only: the vendor's own turn
	// (a plugin's until) and the tries after it are kept, so no day is
	// skipped (provider.checkinGate).
	CheckinAt string `json:"checkinAt,omitempty"`
	// CheckinAtOf is one provider's own check-in time of day, in the zone
	// it was set in (ClockIn of ClockCheckinOf), by its check-in's key
	// (CheckinKey): it takes CheckinAt's place for that check-in alone
	// (dsl_492 on X: 给指定的供应商手动设置自动签到时间). One with none
	// follows CheckinAt and isn't kept.
	CheckinAtOf map[string]string `json:"checkinAtOf,omitempty"`
	// RelayCheckins turns a relay's daily check-in on, by provider id: a
	// New API site's own 签到, asked with the account's access token the
	// provider keeps for its balance (provider/relay_checkin.go). Off
	// unless the user turns it on.
	RelayCheckins map[string]bool `json:"relayCheckins,omitempty"`
	// ReplyModel is what a reply's model name says when the request went
	// out under another name than the one asked for (a group's member, a
	// model's own id, a provider/model id): "" the model the agent asked
	// for (issennknight on Discord: an agent warned that
	// deepseek-v4.1-flash came back as deepseek-v4.1-flash-1017), "member"
	// magpie's provider/model id of the member that answered
	// (workbuddy/glm-5.3-flash), for agents that count usage by it (#822),
	// "vendor" the vendor's own text, as every reply said before the
	// asked-for name (ZoeCats on Discord). One the vendor named as asked
	// keeps the vendor's name, a dated one too. Each is for every agent,
	// Claude Code, Claude Desktop and Codex included (gateway's
	// replyNamingOf). A request's X-Magpie-Response-Model says it for
	// that request alone. "asked" is read as "".
	ReplyModel string `json:"replyModel,omitempty"`
	// ConciseOutput asks every model to compress only its final answer:
	// the fixed rule says to lead with the result and omit greetings,
	// restatement, process narration and repeated summaries while keeping
	// code, commands, paths, URLs, numbers, caveats, assumptions and
	// necessary steps complete. It does not change the model, route,
	// reasoning or provider parameters.
	ConciseOutput bool `json:"conciseOutput,omitempty"`
	// MemberModel is ReplyModel "member" as a magpie before ReplyModel
	// kept it: read as that when ReplyModel isn't set, and written beside
	// it for such a magpie (normal).
	MemberModel bool `json:"memberModel,omitempty"`
	// NoLoopGuard lets a streamed reply run on when its reasoning or text
	// is stuck in a loop of the same few lines (#1359). Off, as by
	// default, the gateway ends such a reply with an error.
	NoLoopGuard bool `json:"noLoopGuard,omitempty"`
	// ClaudeLeanPrompt starts a Claude subscription's Claude Code run with
	// the caller's own instructions as its system prompt
	// (--system-prompt-file), in place of Claude Code's (about 1.1K tokens
	// a request on Sonnet 5.5), and not in its first message. Still the
	// real Claude Code, its billing line and identity line kept; off, as by
	// default, the run is the shape every Claude Code run has. A client
	// Claude Code's run is lean either way when its instructions are laid
	// out as Claude Code's own prompt (gateway's sendsClaudeCodePrompt).
	ClaudeLeanPrompt bool `json:"claudeLeanPrompt,omitempty"`
	// ClaudeNoExtraUsage keeps magpie from sending a Claude subscription
	// account a request once a plan window that stops it is used up,
	// where Anthropic would go on on the account's extra usage (usage
	// credits bought beyond the plan, baksili_ on X): routing holds it at
	// 100% of that window, as a Codex account set not to spend its
	// credits (CodexNoCredits), and the user's other accounts, groups and
	// fallbacks take the request. Off, as by default, such an account is
	// sent requests and Anthropic decides whether extra usage pays.
	ClaudeNoExtraUsage bool `json:"claudeNoExtraUsage,omitempty"`
	// ClaudeRegionHold holds a Claude subscription's requests, and the
	// Claude Code runs magpie starts for its accounts, while the network
	// way out they would take is in a region Anthropic doesn't list as
	// supported (internal/gateway/egress, @alterxyz4 on X). A way out not known
	// (the lookup failed) holds nothing. Off, as by default, magpie only
	// warns.
	ClaudeRegionHold bool `json:"claudeRegionHold,omitempty"`
	// ClaudeWaysOut are the ways out to the internet the user lets Claude
	// subscription requests take: regions by ISO 3166-1 code (US), and
	// addresses, an IP or a CIDR range (mamba on Discord). A way out in
	// none of them is judged as one outside Anthropic's list: warned of,
	// and held while ClaudeRegionHold is on. Empty, as by default,
	// Anthropic's Supported Regions Policy decides (egress.Supported).
	ClaudeWaysOut []string `json:"claudeWaysOut,omitempty"`
	// ClaudePrintMode runs a Claude subscription's Claude Code as `claude
	// -p` always. Off, as by default, a model request runs in Claude
	// Code's interactive mode, as a person runs it, and never as -p: the
	// plan counts a -p request at about twice an interactive one, and a -p
	// run starts without the interactive mode's cache. A request it can't
	// take (safeguards, a JSON schema, …), or one it doesn't start for,
	// fails saying why. Reading the plan's allowance (/usage, no model
	// request) is -p either way. (An "Interactive only" claudeTUIOnly,
	// v0.1.2448, is what Off is now, and is no longer read.)
	ClaudePrintMode bool `json:"claudePrintMode,omitempty"`
	// ClaudeRunsMost is how many Claude Code processes a Claude
	// subscription may have running at once: conversations' runs, those
	// waiting for a next turn or on tool results, and one-off tests and
	// allowance reads alike. 0, as by default, has magpie size it from
	// this machine's memory on Linux (its cgroup's limit, else MemTotal),
	// and leaves it unbounded elsewhere: each Claude Code holds about
	// 100 MiB of its own, and a 512 MiB service was OOM-killed (#2956).
	// It is this machine's, not taken from another's settings.
	ClaudeRunsMost int `json:"claudeRunsMost,omitempty"`
	// RefusalRetries is how many more times a request the vendor's safety
	// filter refused, with nothing said, is asked of another account or
	// routing group member (#248), unset for every one left. 0 hands the
	// refusal straight back: to an agent on Anthropic's Messages API as
	// the vendor's own reply, stop_reason "refusal", which Claude Code
	// answers by switching to its fallback model itself (DD on Discord).
	RefusalRetries *int `json:"refusalRetries,omitempty"`
	// RetryAfterCap is the longest Retry-After, in seconds, an agent is
	// told (#5371, tlerbao): a plan's quota running out rests its account
	// until the plan's reset, hours away, and an agent with a fallback
	// chain of its own waited that long before it moved on. The account
	// rests as long either way. Unset, the wait goes out as it is.
	RetryAfterCap *int `json:"retryAfterCap,omitempty"`
	// KeepHeldAfter is how many seconds a held stream waits before sending
	// its 200 and keepalives. Unset or 0 uses 3 seconds. A negative value
	// keeps the HTTP status available until the reply is ready.
	KeepHeldAfter *int `json:"keepHeldAfter,omitempty"`
	// NoAccountDiscovery leaves every agent's sign-in unread (#1535,
	// MaxHaiCom): no credential file, keyring item or agent CLI is asked
	// who is signed in, and no subscription is offered; API-key providers
	// work as before (see AccountDiscoveryOff, provider/discovery.go). Off,
	// as by default, subscriptions are found as ever. This computer's own
	// (KeepOwn), set only by its own switch or `magpie accounts discovery`.
	NoAccountDiscovery bool `json:"noAccountDiscovery,omitempty"`
	// SignInLinkOnly keeps an account's sign-in page out of the default
	// browser: the window (and the command line) shows its link to copy
	// into a browser the user picks, a separate or fingerprint browser
	// (max2020 on Discord). An MCP server's OAuth sign-in from the Library
	// is kept to its link too (hkxhkxhkx on X). Off, as by default, the
	// page opens as ever. A
	// plugin whose own CLI opens its page (Grok Build on macOS and
	// Windows) still does: magpie can't stop that.
	SignInLinkOnly bool `json:"signInLinkOnly,omitempty"`
	// NoStats stops the one event a day that counts magpie's users (see
	// internal/stats).
	NoStats bool `json:"noStats,omitempty"`
	// NoUsageStats keeps which agents, providers and models magpie is
	// used with out of that event, which then counts the user only.
	NoUsageStats bool `json:"noUsageStats,omitempty"`
	// AgentTelemetryOff turns off the telemetry of every agent with a
	// switch for it, an agent found later too, over each agent's own
	// Telemetry row (agent/telemetry_all.go; OipsAnthony on X). Set only
	// by its route, which writes the agents' files as it changes.
	AgentTelemetryOff bool `json:"agentTelemetryOff,omitempty"`
	// NoUpdatePill keeps the header's Update pill away when a newer magpie
	// is out; UpdateSkip is the one version it was hidden for, and a newer
	// one brings it back. Either way magpie still downloads the version and
	// puts it in as it quits, and Settings' version row still offers it.
	NoUpdatePill bool   `json:"noUpdatePill,omitempty"`
	UpdateSkip   string `json:"updateSkip,omitempty"`
	// NoWhatsNew keeps the release notes from opening by themselves after
	// an update (Alex on Discord); Settings' What's new row still opens
	// them.
	NoWhatsNew bool `json:"noWhatsNew,omitempty"`
	// NoAutoUpdate stops magpie asking for a newer version by itself, and
	// so downloading one (#472): only Settings' Check, or magpie update,
	// asks then. UpdateEvery is how often it asks otherwise, in minutes:
	// one of UpdateEveries, 0 for every six hours.
	NoAutoUpdate bool `json:"noAutoUpdate,omitempty"`
	UpdateEvery  int  `json:"updateEvery,omitempty"`
	// NoAutoDownload has a check, by the clock or Settings' Check, only
	// say a newer version is out (with its notes and size) rather than
	// download it (#2296): a metered network or a proxy billed by traffic
	// downloads it only on a click (Download update, the header's Update,
	// magpie update). Off, as by default, a newer version is downloaded
	// as soon as it is found.
	NoAutoDownload bool `json:"noAutoDownload,omitempty"`
	// AutoRestart has the app restart into an update it downloaded by
	// itself, once the gateway it serves has nothing in flight, rather than
	// waiting for a click or for quitting (#2096). Off by default: a
	// restart ends the window and whatever an agent sends next waits for
	// the gateway to be back. Nothing happens with NoAutoUpdate on.
	AutoRestart bool `json:"autoRestart,omitempty"`
	// UpdateMirror is a GitHub download mirror an update's file is fetched
	// through, its prefix put before the release's github.com URL
	// (https://mirror.example/https://github.com/…): "" for none, which is
	// the default — magpie names no mirror of its own. The file is still
	// checked against the SHA-256 the update feed at usemagpie.ai gives,
	// never one from the mirror. magpie update mirror sets it.
	UpdateMirror string `json:"updateMirror,omitempty"`
	// UpdateChannel is which versions an update is offered: "" every
	// version as it comes out, the default; UpdateStable ("stable") one a
	// week, the newest that had been out three days as the week began, or
	// an urgent one (a security hole, a ban risk, lost data) at once, from
	// the update feed's ?channel=stable (ssharpcc on X); UpdateDaily
	// ("daily") one a day, the newest that passed its tests, or an urgent
	// one at once, from ?channel=daily (fishmagic80 on X). Settings' Update
	// channel and magpie update channel set it.
	UpdateChannel string `json:"updateChannel,omitempty"`
	// Vision is the model that describes an image to a model that can't see
	// it: a model's id (provider/model, group/<id>), "off" to turn such an
	// image away, or empty for one magpie picks (see gateway.seer).
	Vision string `json:"vision,omitempty"`
	// VisionEffort is how hard the Image recognition model thinks as it
	// reads an image (MOMO on Discord): a level of catalog.EffortRank,
	// fitted to the model's own levels when it is asked, or empty for
	// magpie's choice, thinking off, or the least the model has where it
	// can't go without (gateway.askVisionWith).
	VisionEffort string `json:"visionEffort,omitempty"`
	// Translate is the model the Plugins page's and the Library's listings
	// are translated into the window's language with (Timzevk on X): a
	// model's id (provider/model, group/<id>), "off" to show them as
	// written, or empty for magpie's choice, memory's reading model while
	// it reads, else Image recognition's, else the automatic one
	// (gui.translateModel).
	Translate string `json:"translate,omitempty"`
	// GroupDraft is the model Smart create and Smart edit draft a routing
	// group with (YALLFM on X: a cheap Image recognition pick drafted
	// them, with no way to ask a stronger one): a model's id
	// (provider/model, group/<id>), or empty for magpie's choice, the one
	// the listings are translated with by default (gui.draftModel). A
	// pick magpie can't find any more is kept, and said.
	GroupDraft string `json:"groupDraft,omitempty"`
	// ImageGen is the model magpie's generate_image tool draws with (the
	// gateway's /v1/images/generations when a request names no model): a
	// model's id, "off", or empty for one magpie picks (gateway.drawer).
	ImageGen string `json:"imageGen,omitempty"`
	// VideoGen is the model a video request that names none is made with
	// (generate_video, the gateway's /v1/videos): a model's id, "off", or
	// empty for one magpie picks (gateway.videomaker).
	VideoGen string `json:"videoGen,omitempty"`
	// VideoGenOwn says this file's VideoGen has its own "off". In a file
	// written before, ImageGen's "off" turned video off too while VideoGen
	// was empty; such a file is read with VideoGen "off" (settleVideo), so
	// video stays off as it was. A new install is settled from the start.
	// Every save writes it.
	VideoGenOwn bool `json:"videoGenOwn,omitempty"`
	// SpeechToText and TextToSpeech are the models speech is turned into
	// text with, and text read aloud with, when a request names none
	// (Hank on Discord, as ImageGen is for images): the chat page's voice
	// input and read-aloud, a page's dictation and tts, Quick check, and
	// the gateway's /v1/audio/* with no model. A model's id
	// (provider/model, group/<id>), "off", or empty for the first one a
	// provider that is on serves (gateway.audioModel). A pick magpie can't
	// find any more is kept and said, and the first one serves meanwhile.
	SpeechToText string `json:"speechToText,omitempty"`
	TextToSpeech string `json:"textToSpeech,omitempty"`
	// SpeechLanguage is the language magpie's speech_to_text tool tells
	// the model is spoken when the agent names none: an ISO-639-1 code
	// (zh, en), or empty for the model to tell.
	SpeechLanguage string `json:"speechLanguage,omitempty"`
	// SpeechVoice and SpeechFormat are the voice and the audio format
	// magpie's text_to_speech tool reads in when the agent names none:
	// empty for alloy, which each vendor's own speech reads in its nearest
	// voice, and for mp3.
	SpeechVoice  string `json:"speechVoice,omitempty"`
	SpeechFormat string `json:"speechFormat,omitempty"`
	// VideoVision is the model magpie's analyze_video tool watches videos
	// with: a model's id, "off", or empty for the first one that takes
	// video a provider that is on serves (gateway.videoSeer).
	VideoVision string `json:"videoVision,omitempty"`
	// VideoVisionEffort is how hard the Video recognition model thinks as
	// it watches: a level of catalog.EffortRank fitted to the model's own,
	// or empty for none sent; analyze_video's effort argument goes over it.
	VideoVisionEffort string `json:"videoVisionEffort,omitempty"`
	// BuiltinOn are magpie's built-in tools the MCP router lists, by the
	// name of the tool that heads each row of the MCP page (BuiltinTools):
	// none until one is turned on there. A tool turned off is neither
	// listed nor run, and its model setting (Vision, ImageGen, Searcher…)
	// still serves the gateway's own uses of it: describing an image to a
	// model that can't see, searching for one that can't, a request to
	// /v1/images or /v1/audio that names no model.
	BuiltinOn []string `json:"builtinOn,omitempty"`
	// ImageTimeout is how long, in minutes, a vendor is given to draw an
	// image and send it (neighbads on X: a slow image endpoint needs more
	// than 5): from 1 to ImageTimeoutMost, 0 for ImageTimeoutDefault.
	// ImageWait reads it.
	ImageTimeout int `json:"imageTimeout,omitempty"`
	// VideoTimeout is how long, in minutes, a video's vendor is given to
	// answer each of its calls: to take the video on, say how it goes, and
	// send it. The video is made between them. From 1 to VideoTimeoutMost,
	// 0 for VideoTimeoutDefault; VideoWait reads it.
	VideoTimeout int `json:"videoTimeout,omitempty"`
	// ImageResolution is the resolution the image MCP asks an image to be
	// drawn at when the agent names no size of its own (skingstyle48487 on
	// X): one of ImageResolutions, "" for the model's own. The gateway
	// asks each vendor for it in its own field (gateway's draw_tier.go).
	ImageResolution string `json:"imageResolution,omitempty"`
	// ClassifyTimeout is how long, in seconds, a routing group's classifier
	// is given to say which intent a turn is (#2934: a Kiro subscription's
	// haiku needed more than 8, the default then): from 1 to ClassifyTimeoutMost, 0 for
	// ClassifyTimeoutDefault. ClassifyWait reads it.
	ClassifyTimeout int `json:"classifyTimeout,omitempty"`
	// GroupSink, GroupFirstToken and GroupPatience are what every routing
	// group does that says nothing of its own (jiezhengj on Discord: set
	// once, not in each group), as provider.Group's Sink, FirstToken and
	// Patience: one rate limited with quota left goes to the back; the
	// seconds a member may take to its first token, 0 to wait; the seconds
	// a request is kept while every member is busy, 0 for
	// provider.PatienceDefault and -1 for off. A group that sets its own
	// keeps it (provider.Group.Sinks, FirstTokenOr, Waits).
	GroupSink       bool `json:"groupSink,omitempty"`
	GroupFirstToken int  `json:"groupFirstToken,omitempty"`
	GroupPatience   int  `json:"groupPatience,omitempty"`
	// Fallback is where every provider's requests go once the provider and
	// its own fallbacks can't take them (GoldenLoaf12h on X: one place to
	// say what a task goes on with, so it never stops): models as agents
	// pick them ("provider/model") and routing groups ("group/<id>"),
	// tried in order after a provider's own Fallback, which is tried
	// first (provider.Fallbacks). A request held to one provider (a token
	// count, a drawing, a decision) never takes it.
	Fallback []string `json:"fallback,omitempty"`
	// BusyLoad puts a model whose plugin reports it busier than this
	// percent behind the others it could go to (plugin.ModelLoad,
	// axelburks on Discord): from 1 to BusyLoadMost-1, past 100 for a
	// vendor that queues, 0 for off. A model with no
	// load reported, or one older than plugin.LoadFresh, keeps its place.
	BusyLoad int `json:"busyLoad,omitempty"`
	// Searcher is the provider that searches the web for a model that
	// can't: "<provider>" with the small model magpie picks of it,
	// "<provider>/<model>", or empty for the one magpie picks
	// (gateway.searcher). "off" allows only configured search APIs.
	// One that is gone, off or can't search gives way to magpie's pick.
	Searcher string `json:"searcher,omitempty"`
	// SearcherThen are the searchers asked in turn, in this order, when
	// the one Searcher names fails or finds nothing, each written as
	// Searcher is (axelburks on Discord: a second provider when the first
	// fails). Read only while Searcher names one; magpie's own pick hands
	// on to the next it would pick by itself.
	SearcherThen []string `json:"searcherThen,omitempty"`
	// SearcherEffort is how hard the searcher's model thinks as it searches
	// (MOMO on Discord): a level of catalog.EffortRank, fitted to the
	// model's own levels when it is asked, or empty to send none, the
	// model's own default (gateway.searchEffort).
	SearcherEffort string `json:"searcherEffort,omitempty"`
	// SearchFirst is what a model that can't search the web is searched
	// for with first, when both a provider and a search API can (#928):
	// SearchFirstAPI for the search APIs, the provider's search after them
	// when they fail; empty for the provider first, as before.
	SearchFirst string `json:"searchFirst,omitempty"`
	// SearchAll is that magpie searches for every model, one whose
	// provider searches the web by itself too (cybercaius on Discord):
	// the client's search is answered by the searcher and the search APIs,
	// as for a model that can't, and the provider is sent no search tool.
	// Only while magpie can search for it (gateway.magpieSearches).
	SearchAll bool `json:"searchAll,omitempty"`
	// SearchFetch gives magpie's guarded web_fetch tool to a search turn
	// whose model has no fetch tool of its own (Claude subscriptions for
	// now, #9030) and whose client offered none, reading pages with
	// PageReader (else magpie's own fetch). Off by default: a fetched
	// page's text can steer the model into fetching other URLs.
	SearchFetch bool `json:"searchFetch,omitempty"`
	// SearchCount is how many pages a client's search is answered with
	// when it names no count, as Claude Code's WebSearch and Codex's
	// web_search never do (#5545, mdwsk88): from 1 to SearchCountMost, 0
	// for SearchCountDefault. A web_search call that names a count (the
	// web-search MCP server's) is answered with that.
	SearchCount int `json:"searchCount,omitempty"`
	// PageReader is what reads a page for web_fetch and the chat page's
	// read_url (iwinux on Discord): "" for magpie's own fetch, or the
	// vendor id of a search API a plugin gives that reads pages too
	// (provider.SearchVendor.Reads). That API is asked first, with its
	// keys, and magpie's own fetch reads the page when it fails; a page
	// at a private address never goes to it (gateway.readPage).
	PageReader string `json:"pageReader,omitempty"`
	// TrayUsages are the subscriptions and plans whose windows are shown
	// beside the tray icon, in the order shown, each by its provider and
	// account ("claude|a@b.c"), or a key's fingerprint on the card of one
	// of a provider's keys (provider.QuotaCardID, #9103); none when empty.
	TrayUsages []string `json:"trayUsages,omitempty"`
	// TrayUsage is TrayUsages' first, all a magpie before them read: a file
	// with it and no TrayUsages shows that one, and it is kept written for
	// an older magpie to go on showing it.
	TrayUsage string `json:"trayUsage,omitempty"`
	// TrayUsageEvery is how often, in minutes, that text is brought up to
	// date; 0 is every 3 (one of TrayEvery).
	TrayUsageEvery int `json:"trayUsageEvery,omitempty"`
	// TrayNoLogos draws the Mac menu bar's cards without their logos: each
	// is its windows stacked alone, a thin line between one card and the
	// next.
	TrayNoLogos bool `json:"trayNoLogos,omitempty"`
	// TrayNoBird leaves magpie's bird out of the Mac menu bar while the
	// cards are there, the cards alone (KevinXC on Discord); a click on one
	// still opens the panel, and with no cards the bird is shown.
	TrayNoBird bool `json:"trayNoBird,omitempty"`
	// TrayAnthropicMark draws Claude's cards in the Mac menu bar with
	// Anthropic's "A\" mark in place of Claude's logo (qingnianxiaozhe on
	// X); off by default, Claude's logo as the Usage page has it.
	TrayAnthropicMark bool `json:"trayAnthropicMark,omitempty"`
	// TrayNoNumber keeps magpie's icon in Windows' tray while cards are
	// picked; off by default, the icon is the first card's figure
	// (Benjaminliang_1 on X), as Windows' tray shows no text beside it.
	TrayNoNumber bool `json:"trayNoNumber,omitempty"`
	// TrayPace puts each window's Pace number beside its figure in the
	// menu bar ("42% +12%"), as the Usage page's cards have it (fflake33
	// on Discord); off by default, as it widens every card.
	TrayPace bool `json:"trayPace,omitempty"`
	// TrayNoCost leaves money out of magpie's own totals in the menu bar:
	// the today and last-7-days cards, their tooltips and the tooltip with
	// no cards say the tokens alone (BussanQ on Discord); off by default,
	// the cost shown.
	TrayNoCost bool `json:"trayNoCost,omitempty"`
	// TrayWindows are, by subscription or plan (a provider's id, every
	// account of it alike), the windows its menu bar card shows, each by
	// how long it runs ("5h", "7d", "month": gui.trayWindowKind), so a
	// vendor reordering or renaming them changes nothing (StrikingRaw on
	// X: Claude's 5h alone, not two small numbers). A provider not named
	// shows every window, as before; one whose named windows are all gone
	// shows every window too, never an empty card.
	TrayWindows map[string][]string `json:"trayWindows,omitempty"`
	// Lightweight lets the webview of a window closed — the tray panel or
	// the main window — go once it has stayed closed a while, and makes it
	// again when it is opened (#580): less memory, a moment's wait. This
	// computer's own (KeepOwn). Nil is off: a window made again on each
	// opening was too slow to have by default (the owner, 10-21: "太卡");
	// one who turned it on keeps it on (LightweightOn).
	Lightweight *bool `json:"lightweight,omitempty"`
	// GPURendering is Linux's Settings › General › Advanced › GPU
	// rendering: whether WebKitGTK composites the pages on the GPU, read
	// at the app's start (gui's webkit_linux.go). Nil is magpie's pick for
	// this computer: off without a GPU and under Wayland unless the
	// NVIDIA driver is loaded (ZDegress on X, #5176, #6184). This
	// computer's own (KeepOwn).
	GPURendering *bool `json:"gpuRendering,omitempty"`
	// QuitNoAsk lets a Quit the user chooses quit at once while agents go
	// through magpie, without the question that names them (gui's
	// quitask.go). Off by default, it asks; the question's "Don't ask
	// again" sets it, and Settings › General › Ask before quitting turns
	// it back off (zhujiu on Discord).
	QuitNoAsk bool `json:"quitNoAsk,omitempty"`
	// RestoreOnQuit puts every connected agent's config back as it was
	// before magpie when the app quits, and connects them again at the
	// next start (tudjam17795 on X; agent.RestoreOnQuit). Off by default:
	// a connected agent keeps magpie as it quits. A quit then needs no
	// question, as nothing is left pointing at a gateway that's gone.
	RestoreOnQuit bool `json:"restoreOnQuit,omitempty"`
	// KeepAwake keeps this computer from going to sleep by itself while
	// agents work through the gateway and for a while after (xiao_wang24004
	// on X; internal/awake). This computer's own (KeepOwn).
	KeepAwake bool `json:"keepAwake,omitempty"`
	// NoWSLAgents stops magpie looking in WSL on its own, on Windows
	// (#1264): no distro is listed or probed for agents, their sessions or
	// Claude Code, and the agents found there before aren't shown.
	NoWSLAgents bool `json:"noWSLAgents,omitempty"`
	// KeepAwakeDisplay keeps the display on too while KeepAwake holds the
	// computer awake (#975, Hu9956: an agent recording the screen to check
	// its work found it locked). This computer's own (KeepOwn).
	KeepAwakeDisplay bool `json:"keepAwakeDisplay,omitempty"`
	// GatewayMode is whether `magpie web` shows only what a gateway serving
	// other machines needs (Player on Discord): "on", "off", or "" to
	// decide by itself — on for `magpie web --gateway`, or with no agents
	// on this machine. This computer's own (KeepOwn).
	GatewayMode string `json:"gatewayMode,omitempty"`
	// QuotaLeft shows a subscription's windows by how much of each is left,
	// not used: the Usage page, the tray panel and the menu bar alike.
	QuotaLeft bool `json:"quotaLeft,omitempty"`
	// QuotaReads is when magpie reads subscriptions' allowances and keys'
	// balances from their vendors (#1518, RooobinYe): "" whenever it needs
	// them (the Usage page and tray, routing, alerts, the switch to an
	// account with room), "asked" only when the user asks — the Usage page
	// opened or refreshed, a card's refresh, `magpie quota`/`accounts`.
	// Otherwise the readings kept from the last time stand, marked as of
	// then; an account the vendor turned away for its quota is still read.
	// This computer's own (KeepOwn): magpie at login comes up before the
	// proxy app, and its reads went out direct.
	QuotaReads string `json:"quotaReads,omitempty"`
	// QuotaEvery is how often, in minutes, magpie reads the allowances in
	// the background (Axel Burks on Discord), one of QuotaEveries; 0 is
	// off. The menu bar's number and the alerts share its reading: a read
	// any of them made recently enough serves the others. The tray panel
	// then draws that reading when its Allowances open, and reads again
	// only on Refresh. This computer's own (KeepOwn), as QuotaReads is.
	QuotaEvery int `json:"quotaEvery,omitempty"`
	// UsageAlert is how much of a subscription's or plan's window, in
	// percent, is used when magpie says so with a notification (#368):
	// once for each time the window runs, for every window routing counts
	// (not one set aside, as on-demand spending is); 0 is off.
	UsageAlert int `json:"usageAlert,omitempty"`
	// BalanceAlert is the balance a key or account has fallen to when
	// magpie says so, in that balance's own currency or credits, once until
	// it is topped up past it again; 0 is off.
	BalanceAlert float64 `json:"balanceAlert,omitempty"`
	// ResetReminder is how many hours before a renewal magpie says what
	// would be lost by it (#720): a weekly or monthly window with much of
	// it left before it renews, a reset credit unspent before it runs out;
	// once each. 0 is off.
	ResetReminder int `json:"resetReminder,omitempty"`
	// TurnDoneAlert is how many seconds an agent's turn runs, from the
	// user's prompt to its last reply, before magpie says it is done with a
	// notification (itieniu on X): a long task set going while the user
	// works elsewhere. Only turns the app's own gateway serves; 0 is off.
	TurnDoneAlert int `json:"turnDoneAlert,omitempty"`
	// MaskAlert has magpie say with a notification when masking swaps a
	// value it never masked before (Must2333 on X): its kind and how many,
	// never the value, a burst said once and at most once a minute. Only
	// requests the app's own gateway serves; off until turned on.
	MaskAlert bool `json:"maskAlert,omitempty"`
	// BarkServer and BarkKey are where every alert above is also sent as a
	// push to the iOS Bark app (EV_John_Liu on X): the server ("" is
	// https://api.day.app, or a self-hosted Bark server's address) and the
	// device key the app shows. The key is a secret: the Settings page is
	// told only that one is set, and a backup or sync without keys leaves
	// it out, as it does GitHubToken. BarkDaily is the time of day, "HH:MM"
	// in the zone it was set in (ClockIn of ClockBarkDaily), a summary is
	// pushed once a day: what today cost and the allowances
	// near their end; "" is off.
	BarkServer string `json:"barkServer,omitempty"`
	BarkKey    string `json:"barkKey,omitempty"`
	BarkDaily  string `json:"barkDaily,omitempty"`
	// TelegramToken and TelegramChat are a Telegram bot's token and the
	// chat it writes to (a numeric id or a public @name), and
	// DiscordWebhook a Discord channel's webhook address: where every
	// alert and the daily summary also go, as Bark's do (gandli on X). The
	// token and the webhook are secrets, kept as BarkKey is: the Settings
	// page is told only that one is set, and a backup or sync without keys
	// leaves them out, the chat with its token.
	TelegramToken  string `json:"telegramToken,omitempty"`
	TelegramChat   string `json:"telegramChat,omitempty"`
	DiscordWebhook string `json:"discordWebhook,omitempty"`
	// TelegramAPI is the Bot API server Telegram's alerts go to, where
	// api.telegram.org is blocked: a self-hosted one or a proxy to it
	// (Hexguu on X). "" is Telegram's own. No secret, as BarkServer isn't:
	// the token goes in the path of each request, not here.
	TelegramAPI string `json:"telegramAPI,omitempty"`
	// PushoverToken and PushoverUser are a Pushover application's API token
	// and the user (or group) key it sends to (VersunPan on X): secrets
	// both, kept as the Telegram token is.
	PushoverToken string `json:"pushoverToken,omitempty"`
	PushoverUser  string `json:"pushoverUser,omitempty"`
	// DingTalkWebhook and DingTalkSecret are a DingTalk group's custom
	// robot: its webhook address (with its access_token) and its signing
	// secret (加签, SEC…; "" for a robot that checks a keyword or an IP
	// instead). ServerChanKey is a ServerChan (Server酱) SendKey: Turbo's
	// SCT…, Server酱³'s sctp<uid>t… or Max's scx-<uid>-… (yingxianyu on
	// X). Secrets all three, kept as the Telegram token is.
	DingTalkWebhook string `json:"dingtalkWebhook,omitempty"`
	DingTalkSecret  string `json:"dingtalkSecret,omitempty"`
	ServerChanKey   string `json:"serverChanKey,omitempty"`
	// PlainNames has the model lists magpie gives agents name each model
	// by its name alone, without its provider's or "routing group" after it
	// (#335) — but for two in one list that would read the same, which keep
	// it (see provider.Labels).
	PlainNames bool `json:"plainNames,omitempty"`
	// PlainOwnNames, with PlainNames off, has those lists name a model the
	// user gave a name of their own by that name alone, just as they wrote
	// it (#92: "Opus 5.5", not "Opus 5.5 · Claude Code"), the vendor's names
	// keeping their provider's after them (see provider.Labels).
	PlainOwnNames bool `json:"plainOwnNames,omitempty"`
	// IDNames has those lists name each model by its id, "codex/gpt-5.5",
	// over PlainNames and PlainOwnNames, which it keeps for when it is
	// turned off (#8645; provider.SuffixID). A name the user gave stays.
	IDNames bool `json:"idNames,omitempty"`
	// ProviderFirst has those lists name each model with its provider's
	// before its name, "DeepSeek · DeepSeek V4", so an agent's picker that
	// sorts by name keeps each provider's together (Sinian__ on X;
	// provider.SuffixFirst). Like IDNames it is set over PlainNames and
	// PlainOwnNames, which it keeps, and the two are never on together.
	ProviderFirst bool `json:"providerFirst,omitempty"`
	// AgentSuffix is an agent's own Provider in model names, by the id
	// its lists are kept by (lower-cased): "on", "own", "off", "id" or "first", over
	// PlainNames and PlainOwnNames for that agent alone (KillTry27355 on
	// X). An agent it doesn't name follows those two (provider.LabelsFor).
	AgentSuffix map[string]string `json:"agentSuffix,omitempty"`
	// BareModelIDs has the gateway's /v1/models list each model by its id
	// without the provider as well ("gpt-5.6-sol" beside
	// "codex/gpt-5.6-sol"), for clients moved from another proxy that ask
	// for bare ids (love1sbug on X; provider.BareEntries). Off by default.
	BareModelIDs bool `json:"bareModelIDs,omitempty"`
	// BareModelIDsOnly, with BareModelIDs, has the list give a model its
	// bare id in place of the provider/model ids it stands for, not beside
	// them (qQianye on X: a client of a Docker magpie listed every model
	// twice, and a gateway has no Agents page to pick models on). A
	// provider/model id the bare one doesn't reach stays (provider.BareOnly).
	BareModelIDsOnly bool `json:"bareModelIDsOnly,omitempty"`
	// CodexAgentsV1 has the OpenAI models magpie hands Codex — the ChatGPT
	// account's own, their codex/ ids, the groups one is in, and those a
	// provider that seals as that backend does serves (catalog.Model.Seals:
	// a relay of it, brethhbbm on X) — say
	// multi_agent_version "v1" (#141): their subagents are then handed
	// their tasks as text, which a magpie-served subagent can read, where
	// V2's are sealed by OpenAI's server, and it is V1 that a ChatGPT
	// lead's subagent on a magpie-served model needs (a V2 task to a
	// non-ChatGPT model fails). Codex's own features.multi_agent_v2 would
	// still win: where it is on in the config magpie routes, magpie says so
	// (internal/agent/codex.go, and the Settings row) and leaves it to the
	// user to turn off. A thread keeps the version it started with.
	CodexAgentsV1 bool `json:"codexAgentsV1,omitempty"`
	// CodexTitles is where the requests Codex makes for a thread's title
	// (thread_title, thread_title_reconsideration: a hidden turn of their
	// own, on Codex's own model through its ChatGPT sign-in) go (#705): ""
	// as Codex sends them, "off" answered by magpie with no title and sent
	// nowhere, or a model's id (provider/model, group/<id>) that writes it.
	CodexTitles string `json:"codexTitles,omitempty"`
	// CodexDescriptions is where the request Codex makes for a thread's
	// description (thread_description: its own hidden turn, on Codex's own
	// model through its ChatGPT sign-in) goes: "" as Codex sends it, "off"
	// answered by magpie with no description and sent nowhere, or a
	// model's id (provider/model, group/<id>) that writes it. It is not
	// CodexTitles: a description asks for {"description"} alone.
	CodexDescriptions string `json:"codexDescriptions,omitempty"`
	// CodexPredictions is where the request Codex's app makes to predict
	// the user's next message for its composer (composer_predictions: a
	// hidden turn on a fork of the whole conversation, on the thread's own
	// model through its ChatGPT sign-in) goes (#1970, pluo): "" as Codex
	// sends it, "off" answered by magpie with no prediction and sent
	// nowhere, or a model's id (provider/model, group/<id>) that writes it.
	CodexPredictions string `json:"codexPredictions,omitempty"`
	// CodexAutoReview is the model Codex's auto-review (approvals_reviewer
	// = "auto_review": the guardian that decides an approval in the user's
	// place) runs on (#938): a model's id (provider/model, group/<id>) put
	// in every entry of the list magpie hands Codex as
	// auto_review_model_override, which Codex takes before its own
	// codex-auto-review or the conversation's model at low effort. ""
	// leaves the list as it was. CodexAutoReviewSession has each of
	// magpie's entries name itself, so the review runs on the session's
	// model when that is one of magpie's, not on codex-auto-review through
	// the ChatGPT sign-in (cybercaius on Discord).
	CodexAutoReview string `json:"codexAutoReview,omitempty"`
	// CodexSubagentModel is the model the gateway puts every subagent
	// Codex spawns on (a request x-openai-subagent names collab_spawn),
	// whatever model its lead asked for in spawn_agent: a model a ChatGPT
	// account in magpie serves (provider/model), since a subagent's task
	// is sealed for one (willz on Discord). "" leaves each on the model its
	// lead asked for; CodexSubagentLead puts each on the model its lead's
	// own turns go on, even when the lead names another.
	CodexSubagentModel string `json:"codexSubagentModel,omitempty"`
	// CodexServiceTier is the service tier the gateway puts on every
	// request Codex sends, whatever Codex asked (JackyFill on X): "" as
	// Codex asks it (its /fast, Ultra Fast or neither), CodexTierStandard
	// with no tier at all, "priority" (Codex's Fast) or "ultrafast" (its
	// Ultra Fast). Codex's words, as codex-rs ServiceTier::request_value
	// sends them; its Flex is not offered, the ChatGPT backend takes none.
	CodexServiceTier string `json:"codexServiceTier,omitempty"`
	// CodexClient is the Codex client magpie presents to the ChatGPT
	// backend on a signed-in account's requests (ouhthuo on X): "" is Codex
	// CLI (originator codex_cli_rs), "desktop" the Codex app (originator
	// "Codex Desktop"), each with the User-Agent that client sends.
	CodexClient string `json:"codexClient,omitempty"`
	// CodexOpen is what Codex opens in from its Agents row menu
	// (Yink88564391 on X): "app" the Codex desktop app, "terminal" the CLI
	// in a terminal. "" is the app where one is installed, else the
	// terminal. It belongs to this computer.
	CodexOpen string `json:"codexOpen,omitempty"`
	// DesktopSubagentModel is the model the gateway puts Claude Desktop's
	// subagent tool turns on. "" leaves them on the model their lead asks
	// for; tool-less helpers and the lead's own turns are never moved.
	DesktopSubagentModel string `json:"desktopSubagentModel,omitempty"`
	// AgySubagentModel is the model the gateway puts Antigravity CLI's
	// requests for its own Gemini models on: its subagents' tiers (flash,
	// pro, flash_lite), workflow agents and swarm workers, which name only
	// agy's built-in models. "" leaves them on the model they ask for.
	AgySubagentModel string `json:"agySubagentModel,omitempty"`
	// DesktopGateway is the https:// address of this computer that Claude
	// Desktop's profile is pointed at instead of loopback, so its built-in
	// SSH remote sessions can reach the gateway ("" for this computer's
	// own 127.0.0.1). It is one of LANURLs, and holds only while sharing is
	// on (agent.desktopGateway).
	DesktopGateway string `json:"desktopGateway,omitempty"`
	// DesktopSubagentEffort fixes Desktop's subagent tool turns at this
	// reasoning level. Empty keeps the effort each request asks for.
	DesktopSubagentEffort string `json:"desktopSubagentEffort,omitempty"`
	// DshCompactModel is the model the gateway puts DeepSeek Harness's
	// compaction of its context on, whatever model the session is on:
	// a switch away from a model whose provider has run out of its limit
	// compacts on the old model first, and failed with it (#5395). ""
	// leaves each compaction on the model it asks for.
	DshCompactModel string `json:"dshCompactModel,omitempty"`
	// CodexCompactModel is the model the gateway puts Codex's own
	// compaction of its context on, when it is made by magpie (a model of
	// magpie's, not a ChatGPT account's sealed one). "" leaves each on the
	// session's model.
	CodexCompactModel string `json:"codexCompactModel,omitempty"`
	// CodexSuggestions is the model the Codex app's prompt suggestions
	// (its background ambient_suggestions turn, which reads the project
	// and connected apps, and their safety check) go on: "" as Codex
	// sends them, else a model's id (provider/model, group/<id>). Codex's
	// own Settings › Configuration › Homepage suggestions turns them off.
	CodexSuggestions string `json:"codexSuggestions,omitempty"`
	// FullContext has Codex, Claude Code and Grok Build told a model's whole context
	// window. Off, a window above WorkingWindow is told as WorkingWindow,
	// so they compact a long conversation there instead of sending ever
	// more of it on every turn (X: Chen, a 1M DeepSeek model through
	// Codex and Claude Code took 70–90s to its first token at 550K):
	// what OpenAI does with its own models, 272K though they can take
	// more, and Anthropic with its, 200K unless a [1m] one is picked.
	FullContext bool `json:"fullContext,omitempty"`
	// DesktopLongest has Claude Desktop list a model of 1M tokens or more
	// once, as its 1M entry (its id with Claude Code's "[1m]"), instead of
	// twice (#1272): Desktop adds a "1M context window" entry beside any
	// gateway model whose max_input_tokens is 1M or more and whose id has no
	// "[1m]", and adds none to one whose id has it. Off, as before, it shows
	// both, the plain one compacting at Claude Code's 200K.
	DesktopLongest bool `json:"desktopLongest,omitempty"`
	// DesktopIsolated runs Claude Desktop on magpie in a folder of its own
	// (#5671): magpie's 3p mode goes into
	// ~/Library/Application Support/Claude-Magpie-3p instead of Claude and
	// Claude-3p, and ~/Applications/Claude Magpie.app starts Desktop with
	// --user-data-dir set to it, beside the user's own signed-in Desktop,
	// which is left as it is. macOS only (desktopdir.Isolated).
	DesktopIsolated bool `json:"desktopIsolated,omitempty"`
	// DesktopIsolatedClaude gives that Desktop's Code tab a Claude Code
	// config folder of its own (#6459, xMopf7RF on X): Claude Magpie.app
	// starts Desktop with CLAUDE_CONFIG_DIR set to ~/.claude-magpie-desktop,
	// and magpie writes the windows and capabilities of Desktop's models
	// there instead of ~/.claude/settings.json. The folder starts with none
	// of ~/.claude's CLAUDE.md, skills, plugins or history. Turned on when
	// a Claude Magpie is made new (no Claude-Magpie-3p yet) and the user
	// never chose (xMopf7RF on X: a twin like a phone's app clone); one
	// made before keeps what it had.
	DesktopIsolatedClaude bool `json:"desktopIsolatedClaude,omitempty"`
	// DesktopIsolatedClaudeChosen: the user set DesktopIsolatedClaude
	// themselves (the Advanced fold, `launcher claude-dir`), so a new
	// Claude Magpie never turns it on over their off.
	DesktopIsolatedClaudeChosen bool `json:"desktopIsolatedClaudeChosen,omitempty"`
	// GuideHidden: the user put away the Agents page's Get started card
	// (wangye1644294 on X) before finishing it. Kept here, not in the
	// page's storage, so the panel, the window and a reload agree.
	GuideHidden bool `json:"guideHidden,omitempty"`
	// PanelArtHidden: the user turned off the tray panel's Artifacts tab,
	// its newest artifacts, from the tab's own menu (Phoen1xCode on
	// Discord); Settings › General brings it back. Shown by default
	// (@WJaunita45604 on X asked for them).
	PanelArtHidden bool `json:"panelArtHidden,omitempty"`
	// CompactAt is the window told for a longer one when FullContext is
	// off, in tokens: 0 is WorkingWindow (#876: 272K was the only one).
	// A provider's or a model's own (ModelCompacts) comes before it.
	CompactAt int `json:"compactAt,omitempty"`
	// ContextCap is the longest context window any model is told, in
	// tokens, for every model that has no window of its own set by the user
	// (a model's, or its provider's "*"): the one cap that replaces setting
	// each model's (WJaunita45604 on X). 0 is no cap. It only lowers: a
	// model whose window is shorter, or not known, is told what it was.
	ContextCap int `json:"contextCap,omitempty"`
	// ContextCapAll makes ContextCap hold a window the user set themselves
	// too (a model's, or its provider's "*"): the shorter of the two is
	// told. Off, the user's own window wins even when it is longer.
	ContextCapAll bool `json:"contextCapAll,omitempty"`
	// AgentCompacts is Long conversations of an agent's own, by its kind
	// (CompactAgents), over CompactAt and FullContext for that agent alone
	// (molianyin4227 on Discord: models differ, so one size for every
	// agent fits none). An agent with none follows those two (ForAgent).
	AgentCompacts map[string]AgentCompact `json:"agentCompacts,omitempty"`
	// AgentCompactPcts is where in its window an agent compacts, as a
	// percent, by its kind (CompactPctAgents; moooyo on Discord: compact
	// once 65% of the context is used). The window is the one Long
	// conversations gives the agent (the working window, a size typed, a
	// model's own Compact at, or the whole window under Full window), so
	// 65 under Full window is 65% of the model's whole context. An agent
	// with none compacts where it does by default. See CompactPercent.
	AgentCompactPcts map[string]int `json:"agentCompactPcts,omitempty"`
	// AgentContexts is the context window an agent is told for a model, when
	// it is not the one every agent is told (ul3140773077392 on X: dsh
	// compacts earlier than Codex does at the same window, so its window
	// wants setting apart). By the agent's list id (Agent.ListsFor), then
	// the model as the catalog has it ("provider/model", or "group/<id>"),
	// "provider/*" for every model of a provider, a bare model id for that
	// model at any provider, and "*" for all of them (which only shortens a
	// window, as a provider's "*" does, and past a model's own window tells
	// it that one as set by the user). An agent with none is told the
	// model's own, or a group's. A window set here is one the user typed:
	// Codex, Claude Code and Claude Desktop run the model to it, not to the
	// working window, unless a Compact at is typed.
	AgentContexts map[string]map[string]int `json:"agentContexts,omitempty"`
	// CodexAsyncCompact has Codex (0.163 on) compact a long conversation
	// in the background, while its turn goes on, once it is past
	// CodexAsyncCompactPercent of the model's window (#2490, lantern2077
	// on Discord): [features.async_compaction] enabled in the config Codex
	// is routed through, and capabilities.remote_compaction = "v2" on
	// magpie's provider table, without which Codex never starts one on a
	// provider other than OpenAI's. A value the user set there is theirs
	// and stays (internal/agent/codex_async.go).
	CodexAsyncCompact bool `json:"codexAsyncCompact,omitempty"`
	// CodexAsyncCompactPercent is that share, 1–100; 0 is Codex's own, 65.
	CodexAsyncCompactPercent int `json:"codexAsyncCompactPercent,omitempty"`
	// ChinaMirror is the Plugins page's 「国内镜像」 switch: the plugin list,
	// npm (the plugins' packages and what npm says of them) and Bun's
	// downloads are asked of mirrors in China first, and of their official
	// addresses after (see source.China).
	ChinaMirror bool `json:"chinaMirror,omitempty"`
	// NPMRegistry is the npm registry set on the Plugins page or with
	// `magpie plugin registry`: plugins are installed from it and npm's
	// answers asked of it, before a registry the user's .npmrc, bunfig or
	// shell names and before the 「国内镜像」 switch (plugin.Registry).
	// "" leaves it to those.
	NPMRegistry string `json:"npmRegistry,omitempty"`
	// TextSize is how large the window's and the tray panel's pages are
	// drawn, in percent (one of TextSizes): the webviews' own zoom, as a
	// browser's, so the text and everything around it grow together.
	TextSize int `json:"textSize,omitempty"`
	// How the agents are listed, by agent id. AgentOrder comes first, as
	// ordered; an agent it doesn't name (one installed since) follows in
	// magpie's own order. A hidden agent is folded away at the bottom of the
	// list; a shown one stays in view even while nothing is set on it, which
	// otherwise folds it away too. The agents' own files never hear of it.
	AgentOrder   []string `json:"agentOrder,omitempty"`
	AgentsHidden []string `json:"agentsHidden,omitempty"`
	AgentsShown  []string `json:"agentsShown,omitempty"`
	// AgentsHere are the agents, by id, whose picks (model, effort…) stay
	// on this computer (chenxiang0010 on Discord), as an MCP server can:
	// sync, a Restore and a backup file neither bring another computer's
	// picks in for one nor take this computer's up. This computer's own.
	AgentsHere []string `json:"agentsHere,omitempty"`
	// UsageOrder is how the Usage page's cards are listed, by provider id,
	// as they were dragged there; one it doesn't name follows in magpie's
	// own order. Only the page's: the order providers are tried in is the
	// Providers page's.
	UsageOrder []string `json:"usageOrder,omitempty"`
	// PluginPageOrder is how the sidebar lists the plugins' pages, by page
	// key, as they were dragged there; a page it doesn't name follows.
	PluginPageOrder []string `json:"pluginPageOrder,omitempty"`
	// PluginPagesFolded folds the sidebar's Plugins group, the plugins'
	// own pages, under its heading (chen on Discord, 12-05). Kept here,
	// not in the browser, so it holds over an update (a Docker image
	// pulled again on the same /config) and in another browser.
	PluginPagesFolded bool `json:"pluginPagesFolded,omitempty"`
	// NavFolded are the sidebar's other groups folded under their
	// headings, by name: work, models, insights, extend (chen in #help,
	// 12-06). Kept here for the same reason; Plugins' stays above.
	NavFolded []string `json:"navFolded,omitempty"`
	// ProviderGroups are the groups the user made on the Providers page to
	// tidy a long list (#7230), each folded or open as it was left. They
	// change how that page shows the list and nothing else: routing, the
	// providers' ids and the order they are tried in never read them.
	// Kept here, not in the browser, so every browser (Docker's GUI opened
	// from several) and a new image on the same /config show them alike.
	ProviderGroups []ProviderGroup `json:"providerGroups,omitempty"`
	// ProviderUngroupedAt is where that page draws the providers in none
	// of ProviderGroups, under their own Ungrouped header, while there are
	// groups (chen on Discord): after this many groups, or after them all
	// when unset, which is where it starts and where a new group goes
	// above it. ProviderUngroupedFolded is that header folded.
	ProviderUngroupedAt     *int `json:"providerUngroupedAt,omitempty"`
	ProviderUngroupedFolded bool `json:"providerUngroupedFolded,omitempty"`
	// PanelUsageHidden are the subscriptions, by provider id, that the tray
	// panel's Allowances tab leaves out (H20 on Discord). It is what the
	// panel shows, nothing more: routing, caps, the Usage page and the menu
	// bar's cells still have them. The panel's order is UsageOrder, and it
	// leaves out what UsageCardsHidden and UsageWindowsHidden do too.
	PanelUsageHidden []string `json:"panelUsageHidden,omitempty"`
	// UsageAgentsHidden are the clients, by the id the ledger records them
	// under ("curl", "Go-http-client", an agent's id), that the Usage page's
	// Agents list leaves out (ikunbots on X). It is that list's only: the
	// ledger keeps their calls, and the totals and the chart count them.
	UsageAgentsHidden []string `json:"usageAgentsHidden,omitempty"`
	// UsageCardsHidden are the allowance cards the Usage page's Overview
	// leaves out (whqtian_07012 on Discord), each as its tray card id (the
	// provider id, then "|" and the account when there is one, or a key's
	// fingerprint: provider.QuotaCardID, #9103) and "|plan"
	// or "|balance", so StepFun's balance card goes while its plan card
	// stays. Only what is shown: the tray panel's Allowances tab, the menu
	// bar's cells, tooltip and Windows' tray figure, and the TUI's Usage
	// page leave them out too (onkashiko on X; provider.ShownQuotas), while
	// routing, caps and counting keep them. TrayUsages keeps a hidden
	// card's cell, which shows again with the card.
	UsageCardsHidden []string `json:"usageCardsHidden,omitempty"`
	// UsageWindowsHidden are the quota rows of an allowance card that the
	// Overview leaves out (wangshaowei39 on X: Antigravity's Claude & GPT
	// rows unwanted), each as the provider id, "|" and the row's group: a
	// pool's or a model family's name, else the window's name. Every
	// account of the provider alike. A card is never left with none: when
	// every row is named, all show. Only what is shown, there, in the tray
	// panel, the menu bar and the TUI's Usage page.
	UsageWindowsHidden []string `json:"usageWindowsHidden,omitempty"`
	// UsageBound shows one provider's allowance cards inside another's on
	// the Usage page's Overview (FrankYa25198244 on X: a relay's own quota
	// source on the card of the provider it pays for), keyed by the
	// provider id whose cards are moved to the provider id of the card that
	// takes them. Only what the Overview shows: routing, key holds, alerts
	// and the quota history keep each provider apart, the tray panel, menu
	// bar and TUI draw them apart, and a pair taken out shows the cards on
	// their own again. A provider bound to itself or to one that is bound
	// on is shown on its own.
	UsageBound map[string]string `json:"usageBound,omitempty"`
	// ClientAgents counts a client magpie doesn't know as one of the agents
	// it does, on the Usage and Sessions pages (#1958, NorethSea): a bridge
	// that starts Codex's app-server under a name of its own
	// ("hermes-codex-thread-bridge") is counted as Codex. Keyed by the
	// client's name as the ledger records it, lower-cased, to the agent's
	// id. Only what the pages report: the ledger keeps the client's own
	// name, and routing, keys, caps and budgets go on by it. A pair taken
	// out counts the client on its own again, the history with it.
	ClientAgents map[string]string `json:"clientAgents,omitempty"`
	// UsageCleared are the user's clears of the Usage page's figures
	// (CrazyMouse_TT on X: a local model benchmarked again from nothing),
	// each the calls up to its time, of one provider's model or of
	// everything. Only what the usage pages report: usage.jsonl keeps every
	// call, and a key's spending limit, the allowances' window holds and
	// the gateway's own reads of its log still count them. It rides the
	// settings part of a sync, so a clear holds on every computer that
	// syncs with this one, other computers' shared days included.
	UsageCleared []UsageClear `json:"usageCleared,omitempty"`
	// Visible narrows the models an agent is shown, by agent id: the
	// families (the tag a provider or group is given), provider ids and
	// group ids its lists hold. An agent it doesn't name is shown them all.
	Visible map[string][]string `json:"visible,omitempty"`
	// HiddenModels are the catalog entries (their ids, "<provider>/<model>"
	// or a group's) taken out of an agent's lists one by one, by agent id,
	// after Visible: a model not named here, a new one among them, is shown.
	HiddenModels map[string][]string `json:"hiddenModels,omitempty"`
	// DisabledModels are models turned off for every request through magpie
	// (#1867), each an exact id or a glob ("*fable*"), matched ignoring case
	// against "<provider>/<model>" and the bare model id: they are left out
	// of every list, and the gateway refuses them on every route.
	DisabledModels []string `json:"disabledModels,omitempty"`
	// PickedModels, for an agent it names, are the only catalog entries its
	// lists show, after Visible (#1337): the user switched the agent to
	// "only models I pick", so a model that comes later, of a new provider
	// or an old one, is not shown until it is ticked. HiddenModels is not
	// read for such an agent. An agent named with no entries is shown none.
	PickedModels map[string][]string `json:"pickedModels,omitempty"`
	// PicksJoin are the agents, by id, shown only the models picked for
	// them (PickedModels) that take in the models picked for a provider as
	// well (eiyuuzaki2333 on X): a model ticked in a provider's editor, as
	// it is added or later, is ticked for them too, so it isn't ticked
	// twice. Another model that comes later still waits to be ticked.
	PicksJoin []string `json:"picksJoin,omitempty"`
	// OwnModelsHidden are the agents, by id, whose pickers leave out the
	// models the agent reaches on its own, not through magpie (DeepSeek
	// Harness's own DeepSeek models, #1642): only magpie's are offered, and
	// one the agent is set to stays.
	OwnModelsHidden []string `json:"ownModelsHidden,omitempty"`
	// OwnModelsShown are the agents, by id, whose own models the user
	// switched on in their model list. Only Codex's is read: Usage only on
	// its ChatGPT subscription leaves them out of its picker (#2530)
	// unless they are here (provider.OwnModelsLeftOut).
	OwnModelsShown []string `json:"ownModelsShown,omitempty"`
	// AgentEfforts are the reasoning efforts the gateway asks for on an
	// agent's requests, by agent id, for an agent whose own config can't
	// carry one (Cursor Private Inference, #1003): one of the levels in
	// provider.MemberEfforts.
	AgentEfforts map[string]string `json:"agentEfforts,omitempty"`
	// OrderedModels is the order an agent's lists put its models in, by
	// agent id and then entry id, as the user dragged them on the Agents
	// page (Codex's, #855): the ones named first, any other after them.
	OrderedModels map[string][]string `json:"orderedModels,omitempty"`
	// FastPicks are the catalog entries ("<provider>/<model>") an agent's
	// picks of are sent in their vendor's fast mode, by agent id (#954):
	// switched by the model in the agent's picker, as a routing group's
	// member is (Group.Fast), without making a group of it.
	FastPicks map[string][]string `json:"fastPicks,omitempty"`
	// UltraPicks are the fast picks an agent's requests for are sent as
	// Ultrafast instead (#1954), by agent id: each is in FastPicks too. An
	// account that doesn't offer Ultrafast on the model is sent priority.
	UltraPicks map[string][]string `json:"ultraPicks,omitempty"`

	// The three maps below, and every one added beside them, are the
	// per-model ones: a field named Model* whose type is a map[string]X,
	// keyed "<provider id>/<model id>" (or "<provider id>/*", for all of
	// that provider's models — CheckModelKey). That is the whole of the
	// convention, and it is what RenamePerModel and the GUI's saving of
	// the settings go by, each of them walking the fields by it rather
	// than by a list kept up to date by hand: a map added here later is
	// moved when a provider is renamed and kept when another page saves
	// the settings, with no line written for it in either place. A field
	// whose keys are not a model's is not one of these, and is not named
	// Model* — Visible, which is by agent id, among them.
	// ModelNames are the names the user gave models, by "<provider
	// id>/<model id>": agents, the gateway's model list and magpie itself
	// show them for the vendor's (see provider.SetModelName).
	ModelNames map[string]string `json:"modelNames,omitempty"`
	// ModelEfforts are the reasoning levels the user keeps of a model's,
	// by "<provider id>/<model id>": the lists magpie hands out offer only
	// those, while the vendor is still asked at any level it has; for a
	// model with no levels known they are the levels given it, and the
	// gateway fits a request to them (see provider.SetModelEfforts,
	// magpie model spec).
	ModelEfforts map[string][]string `json:"modelEfforts,omitempty"`
	// ModelEffortOverrides are the reasoning levels the user said a model
	// takes, by "<provider id>/<model id>", in place of the ones its
	// vendor's list gives (#6845, #8107: a relay listing gpt-6.2-astra with
	// none alone): the gateway fits a request to them and agents are
	// offered them, ModelEfforts still narrowing those (see
	// provider.SetModelSpec's ReasoningOverride).
	ModelEffortOverrides map[string][]string `json:"modelEffortOverrides,omitempty"`
	// ModelReasonless are the models the user said take no reasoning ask,
	// by "<provider id>/<model id>": magpie offers them no levels and
	// sends them no reasoning field, on any API, though their list says
	// they think (see provider.SetModelReasonless; yuexian7 on Discord: a
	// model models.dev lists with reasoning answered reasoning_effort
	// with 422).
	ModelReasonless map[string]bool `json:"modelReasonless,omitempty"`
	// ModelImages is whether the user said a model takes images, by
	// "<provider id>/<model id>". Absent leaves it to the vendor's list.
	ModelImages map[string]bool `json:"modelImages,omitempty"`
	// ModelPrices is what a model costs the user, in USD per million
	// tokens, by "<provider id>/<model id>", and "*" for every model of
	// that provider: a provider models.dev does not list, or one that
	// resells at a multiplier, is otherwise priced at whatever its maker's
	// list price is. "*/<model id>" (AnyProvider) is that model from any
	// provider not priced above, and a session's model named with no
	// provider at all: one whose provider is gone, or one models.dev no
	// longer lists.
	ModelPrices map[string]ModelPrice `json:"modelPrices,omitempty"`
	// ModelOutputs is the most a reply of a model may hold, by "<provider
	// id>/<model id>", and "*" for every model of that provider. Absent
	// leaves it to the vendor's own list and to models.dev, as a context
	// the user has not set is. A model's own value wins over its
	// provider's, and the agents' own files are told of either
	// (see provider.SetModelOutput).
	ModelOutputs map[string]int `json:"modelOutputs,omitempty"`
	// ModelCompacts is where Codex and Claude Code compact a conversation
	// on a model, by "<provider id>/<model id>", and "*" for every model
	// of that provider (#876): the window they are told when the model's
	// own is longer, over CompactAt and FullContext. One at or above the
	// model's window is its whole window.
	ModelCompacts map[string]int `json:"modelCompacts,omitempty"`
	// ModelWires is the name to send a vendor for a model magpie knows by
	// another, by "<provider id>/<model id>", and "*" for every model of that
	// provider. A "*" in the name is the model itself, so one name covers a
	// relay that namespaces its models — vendor-c/* asks for model-3 as
	// vendor-c/model-3 — while a name with no "*" in it sends every model of
	// that key under that one name. Everything else — the catalog agents see,
	// the routing groups, the usage records and what a call is priced at —
	// keeps the name magpie knows the model by.
	ModelWires map[string]string `json:"modelWires,omitempty"`
	// ModelIDs are the ids the user lists a provider's models by, from
	// "<provider id>/<the id magpie lists it by>" to the id the provider
	// itself serves it under (zeewell on X: deepseek-v4.1-flash-1017 known
	// as deepseek-v4.1-flash). The model is listed, picked, grouped, found
	// in routing groups, limited by gateway keys and recorded in usage by
	// that id, and a request for it goes out under the provider's own, as
	// a ModelWires name does (Wires). Keyed by the id it is known by, so one
	// id of a provider is one of its models; a model of the provider's own
	// with that id is not listed while another goes by it. Absent leaves
	// each model to the provider's id (provider.SetModelID).
	ModelIDs map[string]string `json:"modelIDs,omitempty"`
	// ModelAPIs is the one API a model is asked on at its provider, by
	// "<provider id>/<model id>": chat, responses or anthropic, for a relay
	// whose one key serves some models on one and others on another
	// (01huadalang on Discord). Absent leaves it to the vendor's list and
	// to each URL the provider has (see provider.SetModelAPI).
	ModelAPIs map[string]string `json:"modelAPIs,omitempty"`
	// ModelSameAs is the model another vendor sells under another name
	// that a model is, by "<provider id>/<model id>": the routing groups
	// magpie finds (provider's autoGroups) merge it with that one rather
	// than by its own id, for an id no rule of magpie's matches up
	// (kyzhouxu, #583), and a call to it that no list prices is costed at
	// that model's maker's price (provider.SamePriceIn, #2344). Absent
	// leaves it to its id.
	ModelSameAs map[string]string `json:"modelSameAs,omitempty"`
	// UsageAliases are the model ids the user counts as one in Usage and
	// Sessions, from an id to the name it is counted under
	// ("deepseek-v4.1-flash": "deepseek-flash", SlouchyQuill507 on
	// Discord): what spent the same model under two names is one row there.
	// Only how usage is grouped and shown changes: no request, model list
	// or price reads it (provider.SetUsageAlias). Keyed by a bare model id,
	// not "<provider>/<model>", so it is not named Model* and is not one
	// of the per-model maps a provider's rename moves. Absent is none.
	UsageAliases map[string]string `json:"usageAliases,omitempty"`
	// ModelHeaders are the request headers the user gave one model of a
	// provider, by "<provider id>/<model id>", sent on that provider's
	// requests for the model after the provider's own Headers: a name the
	// provider has too, in any case, is the model's (axelburks on
	// Discord). Absent is the provider's alone (provider.SetModelHeaders).
	ModelHeaders map[string]map[string]string `json:"modelHeaders,omitempty"`
	// ModelSystemPrompts are the system prompts the user gave one model,
	// by "<provider id>/<model id>": the gateway adds the text after the
	// agent's own system prompt on every request for that model, whatever
	// agent sends it (liucl on X). Absent is the agent's prompt as sent
	// (provider.ModelSystemPrompt).
	ModelSystemPrompts map[string]string `json:"modelSystemPrompts,omitempty"`
	// ModelTiers is the speed the user gave one model, by "<provider
	// id>/<model id>": "priority" (Codex's Fast) or "ultrafast", sent on
	// every request for the model of an agent with no fast pick of its own
	// for it (kdajenks on X). Absent is the usual speed
	// (provider.ModelTier).
	ModelTiers map[string]string `json:"modelTiers,omitempty"`
	// ModelEffortDeciders are the decision models the user had pick one
	// model's reasoning for each turn, by "<provider id>/<model id>": a
	// model ("provider/model", Jev) or a routing group ("group/<id>"),
	// asked as a routing group whose effort is picked per turn asks its
	// classifier, while the model stays the one the agent asked for
	// (GoldenLoaf12h on X). Absent is the agent's effort
	// (provider.ModelEffortBy).
	ModelEffortDeciders map[string]string `json:"modelEffortDeciders,omitempty"`
	// ModelFastOffered are the models the user said serve Fast (service
	// tier "priority"), by "<provider id>/<model id>", though their
	// vendor's list offers no tier (#8107): Codex is offered Fast on them
	// and the tier an agent asks for is sent. It is no speed of the
	// model's own: that is ModelTiers (provider.FastOffered).
	ModelFastOffered map[string]bool `json:"modelFastOffered,omitempty"`
	// ModelKinds is what the user said a model makes, by "<provider
	// id>/<model id>": "image", "video", "speech" or "transcription", for
	// a provider set up with a base URL whose own model list doesn't say
	// so (shen-joe, #1399).
	// Absent leaves it to the vendor's list and the model's name (see
	// provider.SetModelKind).
	ModelKinds map[string]string `json:"modelKinds,omitempty"`
	// ModelUpstreams is the upstream provider the user picked for one
	// model of an OpenRouter provider, by "<provider id>/<model id>": an
	// endpoint slug of OpenRouter's ("deepinfra/fp4", "anthropic"), sent
	// as its provider routing field on every request for the model
	// (weir2009 on X). Absent is OpenRouter's own choice
	// (provider.SetModelUpstream).
	ModelUpstreams map[string]string `json:"modelUpstreams,omitempty"`
	// ModelProxies is the way out the user picked for one model, by
	// "<provider id>/<model id>": "direct", "global" (the proxy above), a
	// saved proxy ("@id") or an address, over the provider's own for that
	// model's requests alone (rigentei on X: a vendor serving some models
	// only in some regions). Absent is the provider's
	// (provider.SetModelProxy).
	ModelProxies map[string]string `json:"modelProxies,omitempty"`
	// The main window's size as it last settled, width and height, so it
	// opens at it again after a restart: the size it is restored to, kept as
	// it was while it is maximised, and a side fitted to a smaller screen
	// keeps the larger one (gui's settle).
	Window []int `json:"window,omitempty"`
	// WindowMaximised: the main window was maximised (zoomed, on the Mac)
	// when it last settled, so it opens maximised again; Window is still the
	// size it is restored to.
	WindowMaximised bool `json:"windowMaximised,omitempty"`
	// WindowAt is where the main window was last left, its top left corner
	// x and y in the system's coordinates across every screen (points on
	// the Mac, DIPs on Windows, X11's pixels on Linux), so it opens there
	// again after a restart rather than in the middle (jorbenzhu on
	// Discord). Kept only while it isn't maximised, full screen or
	// minimised; not at all under Wayland, where a window can't place
	// itself. gui's openAt moves it onto a screen there now.
	WindowAt []int `json:"windowAt,omitempty"`
	// OnTop keeps the main window above other apps' windows, pinned from
	// its title bar's pin (NovaStudiosss on X: Usage and Routing watched
	// while working elsewhere). This computer's own, as the window's size
	// and place are.
	OnTop bool `json:"onTop,omitempty"`
}

// Arrange puts items in the order the user gave the agents, those named
// first and the rest after in the order they came, and splits off the
// hidden ones, which keep that order too. id names an item's agent.
func Arrange[T any](s Settings, items []T, id func(T) string) (shown, hidden []T) {
	rank := map[string]int{}
	for i, x := range s.AgentOrder {
		if _, dup := rank[x]; !dup {
			rank[x] = i
		}
	}
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b T) int {
		ra, oka := rank[id(a)]
		rb, okb := rank[id(b)]
		switch {
		case oka && okb:
			return ra - rb
		case oka:
			return -1
		case okb:
			return 1
		}
		return 0
	})
	for _, x := range sorted {
		if slices.Contains(s.AgentsHidden, id(x)) {
			hidden = append(hidden, x)
		} else {
			shown = append(shown, x)
		}
	}
	return shown, hidden
}

// LightweightOn says whether lightweight mode is on: only when the user
// turned it on. It was on for a user who never chose, since a hidden
// webview kept for good holds what its page drew while hidden (~20 MB a
// minute on Windows under steady requests, #2515), but each opening then
// waited for the page to load again.
func (s Settings) LightweightOn() bool { return s.Lightweight != nil && *s.Lightweight }

// KeepOwn puts back cur's settings that are this computer's own, which a
// sync or a restored backup never brings from another: the window's size,
// place and whether it was maximised, the proxy (and plugin downloads'), the gateway's port, whether it
// is shared on the local network and the addresses let in to it, whether
// the pages are drawn on the GPU (GPURendering), the
// address Claude Desktop is pointed at (DesktopGateway), what
// its MCP router says of itself, what this magpie is called (Name), the Dock, whether a plain open shows the window (OpenInTray), gateway mode, whether WSL is
// looked in, whether agents' sign-ins are read, when allowances are read, the terminal app a session resumes
// in, the quick panel's shortcut, whether the local masking model is on
// (it is downloaded on this computer alone), how many Claude Code processes may run (its memory),
// whether every agent's telemetry is off (in this computer's files),
// and what the menu bar or tray shows beside magpie's icon (yoooo on
// Discord: usage turned off on a Mac came back from a Windows box that
// shows it; Lullaby: sharing turned on at home came on at work).
func (s *Settings) KeepOwn(cur Settings) {
	s.GatewayConversations = cur.GatewayConversations
	s.GatewayKeepDays, s.GatewayKeepMB = cur.GatewayKeepDays, cur.GatewayKeepMB
	s.SessionReads = cur.SessionReads
	s.Window, s.Proxy, s.Port, s.Dock, s.DockWindow, s.Lightweight = cur.Window, cur.Proxy, cur.Port, cur.Dock, cur.DockWindow, cur.Lightweight
	s.GPURendering = cur.GPURendering
	s.DockNever, s.DockSettled, s.OpenInTray = cur.DockNever, cur.DockSettled, cur.OpenInTray
	s.ProxyCustom, s.Proxies, s.ProxyNames = cur.ProxyCustom, cur.Proxies, cur.ProxyNames
	s.PluginProxy, s.PluginProxyCustom = cur.PluginProxy, cur.PluginProxyCustom
	s.UpdateProxy, s.UpdateProxyCustom = cur.UpdateProxy, cur.UpdateProxyCustom
	s.UpdateSource = cur.UpdateSource
	s.UpdateHook, s.UpdateHookToken = cur.UpdateHook, cur.UpdateHookToken // this container's
	s.WindowMaximised, s.KeepAwake, s.KeepAwakeDisplay = cur.WindowMaximised, cur.KeepAwake, cur.KeepAwakeDisplay
	s.WindowAt, s.OnTop = cur.WindowAt, cur.OnTop
	s.TrayUsages, s.TrayUsage, s.TrayUsageEvery, s.TrayNoLogos, s.TrayNoBird, s.TrayPace, s.TrayNoCost = cur.TrayUsages, cur.TrayUsage, cur.TrayUsageEvery, cur.TrayNoLogos, cur.TrayNoBird, cur.TrayPace, cur.TrayNoCost
	s.TrayWindows, s.TrayNoNumber, s.TrayCurrency, s.TrayAnthropicMark = cur.TrayWindows, cur.TrayNoNumber, cur.TrayCurrency, cur.TrayAnthropicMark
	s.GatewayMode = cur.GatewayMode
	s.NoWSLAgents = cur.NoWSLAgents
	s.QuotaReads, s.QuotaEvery = cur.QuotaReads, cur.QuotaEvery
	s.NoAccountDiscovery = cur.NoAccountDiscovery
	s.LAN, s.AllowIPs, s.MTLS, s.HTTPS = cur.LAN, cur.AllowIPs, cur.MTLS, cur.HTTPS
	s.DesktopGateway = cur.DesktopGateway // an address of this computer
	s.RouterNote, s.RouterAllTools, s.RouterNoCode = cur.RouterNote, cur.RouterAllTools, cur.RouterNoCode
	s.MCPTelemetry = cur.MCPTelemetry
	s.Name = cur.Name // what this magpie is called
	s.FetchPrivate = cur.FetchPrivate
	s.SessionTerminal = cur.SessionTerminal
	s.CodexOpen = cur.CodexOpen
	s.PanelShortcut = cur.PanelShortcut
	s.RedactModel, s.RedactModelName, s.RedactModelScore = cur.RedactModel, cur.RedactModelName, cur.RedactModelScore
	s.RedactModelOff, s.RedactModelAuto = cur.RedactModelOff, cur.RedactModelAuto
	s.RedactModelDir = cur.RedactModelDir       // a folder of this computer's
	s.RedactModelDevice = cur.RedactModelDevice // a GPU of this computer's
	s.ClaudeRunsMost = cur.ClaudeRunsMost
	s.RequestArchiveLocal, s.RequestArchiveLocalMB = cur.RequestArchiveLocal, cur.RequestArchiveLocalMB
	s.AgentsHere = cur.AgentsHere
	// the agents' telemetry is in this computer's files, turned off by
	// this computer's switch
	s.AgentTelemetryOff = cur.AgentTelemetryOff
}

// ProviderGroup is one of the user's groups on the Providers page: a name,
// the providers in it by id (one provider is in one group at most), and
// whether it is folded under its heading.
type ProviderGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members,omitempty"`
	Folded  bool     `json:"folded,omitempty"`
}

// SessionReads is the user's answer to which agents' session files magpie
// reads. Before it is asked (Asked false) no agent's are read. Then an
// agent named in Agents is read as it says, and any other as All says:
// "allow all" is All with no Agents, so an agent installed later is read
// too, and "allow selected" names each agent found then.
type SessionReads struct {
	Asked  bool            `json:"asked"`
	All    bool            `json:"all,omitempty"`
	Agents map[string]bool `json:"agents,omitempty"`
	// Kept: the agents turned off one by one (Keep off, Settings ›
	// Privacy), not only left off among the first choice's list. An agent
	// that is off, found here and not kept is asked about once more
	// (baysonfox on X: Antigravity 2.0 left off beside agy CLI).
	Kept map[string]bool `json:"kept,omitempty"`
}

// Reads says whether agent's session files may be read.
func (r *SessionReads) Reads(agent string) bool {
	if r == nil || !r.Asked {
		return false
	}
	if on, ok := r.Agents[agent]; ok {
		return on
	}
	return r.All
}
