package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
)

var modelsDevURL = "https://models.dev/api.json" // a var for tests

var (
	// loadMu guards loading and Reset: a background Sync (fresh.go) resets
	// while a call is pricing its model
	loadMu sync.Mutex
	loaded bool
	// built are Provider's lists of this load, by provider: dsh's wiring
	// asks for them every 30 seconds, and each built every model again.
	// gen counts Resets, so a list built from an older load isn't kept.
	built map[string][]Model
	gen   int
	mdev  map[string]mdProvider
	// images are the models, by bare id, most of the providers serving
	// them say take images (a few mislabel a text model)
	images map[string]bool
	// inputs are what the models take, by bare id, as most of the
	// providers serving them list it: Gemini's audio, video and pdf beside
	// text and images
	inputs map[string][]string
	// windows are the models' context windows, by bare id, as most of the
	// providers serving them give it
	windows map[string]int
	// outputs are the most tokens their replies may hold, likewise
	outputs map[string]int
	// wholes are the context windows, prompt and reply together, that
	// models.dev gives beside an input limit below them, by bare id and
	// that input limit: gpt-6.2-sol's 1050000 beside its 922000 (WholeOf)
	wholes map[string]map[int]int
	// efforts are the models' reasoning levels, by bare id, as most of the
	// providers that give any for them give them
	efforts map[string][]string
	// thinks are the models, by bare id, most of the providers serving
	// them say reason, levels or not
	thinks map[string]bool
	// names are the models' names, by bare id, as most of the providers
	// serving them give it
	names map[string]string
	// dates are the models' release dates (YYYY-MM-DD), by bare id, as
	// most of the providers serving them give it (ReleasedOf)
	dates map[string]string
	// listed are the bare ids of every model models.dev lists, whatever it
	// says of them: an id listed is never taken for another (renamed)
	listed map[string]bool
	// labs are the models models.dev lists under their lab alone
	// (models.json), by bare id: none of its providers lists them
	labs map[string]mdModel
	// canonical are the bare ids of every model models.dev says an entry is
	// (canonical_model_id, #1520): DeepSeek's deepseek-flash is
	// deepseek/deepseek-v4.1-flash, the id WorkBuddy and the relays serve it
	// under, which no catalog lists by it. One is a model as a listed one
	// is, so it is never taken for another either (renamed)
	canonical map[string]bool
	// normal is the spelling, of the bare ids models.dev knows (listed,
	// canonical or a lab's), that a model's SameModel name is looked up
	// by when no spelling matches as given: kimi-k3.1-pro for Volcengine
	// Ark's kimi-k3-1-pro-261024 (xyenon on Discord). Of several
	// spellings, the one the most entries give (kimi-k3.1-pro over
	// Venice's kimi-k3-1-pro); a tie goes to the first in order.
	normal map[string]string

	syncCh = make(chan struct{}, 1)
)

// CachePath is where `magpie sync` stores the models.dev catalog.
func CachePath() string { return appdir.Join(appdir.Cache(), "models.json") }

func opencodeCache() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "opencode", "models.json")
}

// Source reports which catalog file is in use ("" when only built-ins are).
func Source() string {
	for _, p := range []string{CachePath(), opencodeCache()} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func load() map[string]mdProvider {
	all, _ := loadGen()
	return all
}

// loadGen is load with the Reset count it was loaded at, read under the
// same lock, so what is built of it is kept for that load alone.
func loadGen() (map[string]mdProvider, int) {
	loadMu.Lock()
	defer loadMu.Unlock()
	loadUsed()
	if !loaded {
		loaded = true
		v2 := readEmbeddings()
		mediaPrices = mediaIndexOf(v2)
		func() {
			// magpie's own copy, OpenCode's, then the one magpie ships
			// with (bundled.go): a file that can't be read or parsed is
			// passed over for the next, never read as no catalog
			for _, read := range []func() ([]byte, error){
				func() ([]byte, error) { return os.ReadFile(CachePath()) },
				func() ([]byte, error) { return os.ReadFile(opencodeCache()) },
				func() ([]byte, error) { return bundledCatalog(), nil },
			} {
				b, err := read()
				if err != nil || b == nil {
					continue
				}
				var m map[string]mdProvider
				if json.Unmarshal(b, &m) == nil && len(m) > 0 {
					// and the embedding models v1 leaves out, which
					// models.dev's v2 lists and prices (embeddings.go)
					addEmbeddings(m, v2)
					shareCatalog(m)
					mdev = m
					votes, reasons := map[string]int{}, map[string]int{}
					named := map[string]map[string]int{}
					dated := map[string]map[string]int{}
					sizes, outs := map[string]map[int]int{}, map[string]map[int]int{}
					whole := map[string]map[int]map[int]int{}
					levels := map[string]map[string]int{}
					kinds := map[string]map[string]int{}
					voted := map[string]bool{}
					spelt := map[string]int{}
					listed = map[string]bool{}
					canonical = map[string]bool{}
					// vote is what one entry says of a model, counted for
					// the id it names it by: its window, reply limit,
					// thinking, images, levels and name. One vote a
					// provider for each list it gives a model: a gateway
					// listing it under each host it routes to (llmgateway's
					// deepinfra/…, xiaomi/…) votes its levels once, not
					// once a host.
					vote := func(who, own, by string, x mdModel) {
						if routerIDs[who] {
							return
						}
						spelt[who]++
						// a router's "Anthropic: Claude Mythos 5.2" is the
						// maker's name with the router's prefix (kilo,
						// helicone): counted as the name it prefixes
						if n := unrouted(x.Name); n != "" && n != own && n != who {
							if named[who] == nil {
								named[who] = map[string]int{}
							}
							named[who][n]++
						}
						if x.ReleaseDate != "" {
							if dated[who] == nil {
								dated[who] = map[string]int{}
							}
							dated[who][x.ReleaseDate]++
						}
						// This vote answers what the catalog lists for the
						// model across providers. A verified provider's toggle
						// support is applied only when that provider itself is
						// queried; it must not leak into relays or aggregates.
						if e := x.efforts(""); len(e) > 0 {
							l := strings.Join(e, ",")
							if levels[who] == nil {
								levels[who] = map[string]int{}
							}
							if k := by + "\x00" + who + "\x00" + l; !voted[k] {
								voted[k] = true
								levels[who][l]++
							}
						}
						if x.Thinks || len(x.efforts("")) > 0 {
							reasons[who]++
						} else {
							reasons[who]--
						}
						if slices.Contains(x.Modalities.Input, "image") {
							votes[who]++
						} else {
							votes[who]--
						}
						if x.Modalities.Input != nil {
							l := strings.Join(kindOrder(Kinds(x.Modalities.Input)), ",")
							if kinds[who] == nil {
								kinds[who] = map[string]int{}
							}
							if k := by + "\x00" + who + "\x00in\x00" + l; !voted[k] {
								voted[k] = true
								kinds[who][l]++
							}
						}
						if w := x.window(); w > 0 {
							if sizes[who] == nil {
								sizes[who] = map[int]int{}
							}
							sizes[who][w]++
						}
						if in, ctx := Window(x.Limit.Input), Window(x.Limit.Context); in > 0 && ctx > in {
							if whole[who] == nil {
								whole[who] = map[int]map[int]int{}
							}
							if whole[who][in] == nil {
								whole[who][in] = map[int]int{}
							}
							whole[who][in][ctx]++
						}
						if o := x.Limit.Output; o > 0 {
							if outs[who] == nil {
								outs[who] = map[int]int{}
							}
							outs[who][o]++
						}
					}
					for pid, p := range m {
						for id, x := range p.Models {
							listed[bareID(id)] = true
							if _, _, ok := strings.Cut(x.Canonical, "/"); ok {
								canonical[bareID(x.Canonical)] = true
							}
							OneHourFor(id, x.Cost)
							vote(bareID(id), id, pid, x)
						}
					}
					// and a model no catalog lists by its id, one entries
					// only name as their canonical_model_id (#1520), takes
					// their word for it too: its window, thinking, images
					// and name are the model's, whoever serves it. One
					// listed by its id keeps the answers it has, so nothing
					// known changes.
					for pid, p := range m {
						for id, x := range p.Models {
							if _, _, ok := strings.Cut(x.Canonical, "/"); !ok {
								continue
							}
							if c := bareID(x.Canonical); !listed[c] {
								vote(c, id, pid, x)
							}
						}
					}
					// and a model no provider lists at all, only its lab
					// (models.dev's models.json): a gated one, as Claude
					// Mythos 5.1 is since models.dev took it out of
					// anthropic's list, that a vendor's own list or the
					// account's still serves (iebb on Discord). Its lab
					// file holds what is the model's on every host — name,
					// window, reply limit, thinking, images — and no
					// price. One a provider lists keeps its answers.
					labs = map[string]mdModel{}
					labFile := readLabs()
					for id, x := range labFile {
						b := bareID(id)
						if listed[b] || canonical[b] {
							continue
						}
						if x.ID == "" {
							x.ID = id
						}
						if _, ok := labs[b]; !ok || id < labs[b].ID {
							labs[b] = x
						}
						vote(b, b, "lab:"+id, x)
					}
					for b := range labs {
						listed[b] = true
					}
					windows = map[string]int{}
					for id, by := range sizes {
						windows[id] = mostGiven(by)
					}
					wholes = map[string]map[int]int{}
					for id, ins := range whole {
						wholes[id] = map[int]int{}
						for in, by := range ins {
							wholes[id][in] = mostGiven(by)
						}
					}
					outputs = map[string]int{}
					for id, by := range outs {
						outputs[id] = mostGiven(by)
					}
					inputs = map[string][]string{}
					for id, by := range kinds {
						if l := mostListed(by); l != "" {
							inputs[id] = strings.Split(l, ",")
						}
					}
					efforts = map[string][]string{}
					for id, by := range levels {
						efforts[id] = strings.Split(mostListed(by), ",")
					}
					normal = map[string]string{}
					for id, n := range spelt {
						k := SameModel(id)
						if was, ok := normal[k]; !ok || n > spelt[was] || n == spelt[was] && id < was {
							normal[k] = id
						}
					}
					names = map[string]string{}
					for id, by := range named {
						names[id] = mostNamed(by)
					}
					// the lab's name is its maker's, over what the
					// providers serving the model call it: OpenAI's
					// "o3", not a host's "OpenAI o3"; Mistral's
					// "Mistral Large", not "Large" (shangyuan0818 on X)
					// by every spelling of it (SameModel): kiro's
					// claude-sonnet-4.5 is Claude Sonnet 4.5 as
					// anthropic's claude-sonnet-4-5 is. One its lab names
					// by its very id, "o3", is called by its id. A
					// snapshot's dated id is named by those listing it:
					// Volcengine's deepseek-v4-1-flash-261017 is "DeepSeek
					// V4.1 Flash 1017", not the lab's undated model.
					if lab := labNames(labFile); len(lab) > 0 {
						for id := range spelt {
							if snapshotted(id) {
								continue
							}
							if n, ok := lab[SameModel(id)]; ok && n != "" {
								names[id] = n
							} else if ok {
								delete(names, id)
							}
						}
					}
					dates = map[string]string{}
					for id, by := range dated {
						dates[id] = mostDated(by)
					}
					thinks = map[string]bool{}
					for id, v := range reasons {
						if v > 0 {
							thinks[id] = true
						}
					}
					images = map[string]bool{}
					for id, v := range votes {
						if v > 0 {
							images[id] = true
						}
					}
					labKinEfforts(m)
					return
				}
			}
		}()
	}
	return mdev, gen
}

// Reset forgets the loaded catalog so the next call re-reads the cache,
// and tells Forget: what the provider package built of the old one (the
// windows and output limits of its entries) is kept between requests
// for a moment, and would answer for the old catalog meanwhile.
func Reset() {
	loadMu.Lock()
	loaded = false
	built = nil
	gen++
	resets.Add(1)
	mdev, images, inputs, windows, outputs, efforts, thinks, names, listed, canonical, labs, normal = nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil
	wholes, dates = nil, nil
	loadMu.Unlock()
	if Forget != nil {
		Forget()
	}
}

// resets counts Reset's calls: a catalog read again because it may have
// changed, not one let go of while idle.
var resets atomic.Int64

// Resets is how many times the catalog was forgotten for one that may
// differ (Reset). What was asked of the catalog before may be answered
// otherwise after, though the file's key (CacheKey) is the same: Sync
// writes the file first and resets after.
func Resets() int64 { return resets.Load() }

// Sync downloads the models.dev catalog into CachePath. It serializes with
// itself so a background refresh and a manual one cannot interleave writes.
func Sync(ctx context.Context) error {
	return syncLock(ctx, false)
}

// SyncIfMissing is Sync, but returns nil if a catalog already exists once the
// lock is acquired.
func SyncIfMissing(ctx context.Context) error {
	return syncLock(ctx, true)
}

func syncLock(ctx context.Context, onlyIfMissing bool) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case syncCh <- struct{}{}:
	}
	defer func() { <-syncCh }()
	if onlyIfMissing && Source() != "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsDevURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "magpie")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("models.dev: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	var probe map[string]mdProvider
	if err := json.Unmarshal(b, &probe); err != nil || len(probe) == 0 {
		return fmt.Errorf("models.dev: unexpected payload")
	}
	// written whole through a rename: a reader never sees it half
	// written, and a failed write keeps the last good copy. The same
	// bytes again are only dated now: a Claude account's list asks for a
	// fetch every 45 minutes (Asked), and each one forgot the parsed
	// catalog and rewrote every agent's list for nothing changed.
	changed, err := keepFetched(CachePath(), b)
	if err != nil {
		return err
	}
	// the lab catalog beside it is best effort: without it the provider
	// catalog answers alone, and one kept before is kept
	labsChanged, _ := syncLabs(ctx)
	// and v2's embedding models likewise (embeddings.go)
	embeddingsChanged, _ := syncEmbeddings(ctx)
	if changed || labsChanged || embeddingsChanged {
		Reset()
		Touched() // names, reasoning levels and context windows may be others
	}
	return nil
}

// Stale reports whether no catalog exists or the cache is older than a day
// (fresh.go), or magpie's has no lab catalog or v2 embedding models
// beside it yet (labs.go, embeddings.go).
func Stale() bool {
	src := Source()
	if src == "" || labsMissing() || embeddingsMissing() {
		return true
	}
	st, err := os.Stat(src)
	return err != nil || time.Since(st.ModTime()) > staleAfter
}

// mostListed is the list most providers give; a tie goes to the shorter,
// then the first in order, so the answer doesn't change from run to run.
func mostListed(by map[string]int) string {
	best, n := "", 0
	for l, c := range by {
		if c > n || c == n && (strings.Count(l, ",") < strings.Count(best, ",") || strings.Count(l, ",") == strings.Count(best, ",") && l < best) {
			best, n = l, c
		}
	}
	return best
}

// mostNamed is the name most providers give; a tie goes to the shorter,
// then the first in order, so the answer doesn't change from run to run.
func mostNamed(by map[string]int) string {
	best, n := "", 0
	for s, c := range by {
		if c > n || c == n && (len(s) < len(best) || len(s) == len(best) && s < best) {
			best, n = s, c
		}
	}
	return best
}

// mostDated is the release date most providers give; a tie goes to the
// earlier, the day the first of them served it.
func mostDated(by map[string]int) string {
	best, n := "", 0
	for d, c := range by {
		if c > n || c == n && d < best {
			best, n = d, c
		}
	}
	return best
}

// mostGiven is the size most providers give; a tie goes to the smaller,
// which a prompt fits either way.
func mostGiven(by map[int]int) int {
	best, n := 0, 0
	for w, c := range by {
		if c > n || c == n && w < best {
			best, n = w, c
		}
	}
	return best
}
