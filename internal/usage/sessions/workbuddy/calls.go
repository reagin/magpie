package workbuddy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	pistore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// CodeBuddyDir is CodeBuddy Code's folder: $CODEBUDDY_CONFIG_DIR, else
// ~/.codebuddy, as internal/agent's codebuddy.go finds it.
func CodeBuddyDir() string {
	if d := strings.TrimSpace(appdir.Getenv("CODEBUDDY_CONFIG_DIR")); d != "" {
		return pistore.ExpandHome(d)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codebuddy")
}

// BuddyDir is the folder an agent read here keeps its models.json in.
func BuddyDir(agent string) string {
	switch agent {
	case "codebuddy":
		return CodeBuddyDir()
	case "workbuddy-ai":
		return AIDir()
	}
	return Dir()
}

// Gateway is whether a model id is one WorkBuddy asks magpie's
// gateway for. A routing group's id says so on its own: "group/<id>" is a
// name only a magpie answers to (provider.GroupPrefix), so a call asked for
// under it went to a gateway whichever machine that was, and this file has
// nothing to pair it with. The rest are read from models.json, whose entries
// for magpie (internal/agent's workbuddy.go writes them: vendor "magpie",
// url this gateway's) are the ones WorkBuddy shows in its picker as
// "custom-local:<id>". An entry the user put there for another vendor keeps
// its own usage, so the vendor is read too and not only the prefix.
//
// models.json is the user's own configuration, not a record of the call: take
// magpie's models out of it and the calls made while they were in stop being
// read as the gateway's here, and are counted as the agent's own beside the
// gateway's rows for the same calls. It is the one shape this cannot tell
// from the file alone — WorkBuddy names no provider of its own, as dsh, ZCode
// and OpenCode do — so it is said here and pinned by a test.
func Gateway(id string) bool { return BuddyGateway(Dir(), id) }

// BuddyGateway is Gateway for the models.json in dir: WorkBuddy's,
// or CodeBuddy Code's, which names magpie's models the same way.
func BuddyGateway(dir, id string) bool {
	_, ids := BuddyGatewayIDs(dir)
	return BuddyGatewayIn(ids, id)
}

// BuddyGatewayIn is whether id is a group, or one of ids, the models a
// models.json names as magpie's.
func BuddyGatewayIn(ids map[string]bool, id string) bool {
	const local = "custom-local:"
	if !strings.HasPrefix(id, local) {
		return false
	}
	id = id[len(local):]
	return provider.IsGroupRef(id) || ids[id]
}

// wbEntry is what is read of a models.json entry: its id and whose it is.
type wbEntry struct {
	ID     string `json:"id"`
	Vendor string `json:"vendor"`
}

// buddyModels is one reading of a models.json: the ids it names as
// magpie's, and the digest of the bytes they were read from.
type buddyModels struct {
	sum string
	ids map[string]bool
}

// BuddyModelsHook, when a test sets it, is told of each look at a
// models.json.
var BuddyModelsHook func(dir string)

// BuddyGatewayIDs are the ids of the models the models.json in dir names
// as magpie's, an empty set when it names none (or cannot be read), and the
// digest of the bytes they were read from ("" for none).
//
// It is read through filememo, which reads a file written just now again
// and compares its bytes: one rewritten at the same size within a tick of
// the file system's clock keeps its size and mtime (Linux stamps a write
// from the kernel's coarse clock, HFS+ in whole seconds), and a stamp of
// those alone read the new configuration as the old (#8273).
func BuddyGatewayIDs(dir string) (sum string, ids map[string]bool) {
	if BuddyModelsHook != nil {
		BuddyModelsHook(dir)
	}
	m, err := filememo.Read("sessions buddy models", filepath.Join(dir, "models.json"), func(b []byte) (buddyModels, error) {
		return buddyModels{store.BytesSum(b), parseBuddyModels(b)}, nil
	})
	if err != nil {
		return "", map[string]bool{}
	}
	return m.sum, m.ids
}

// parseBuddyModels are the ids a models.json's bytes name as magpie's.
func parseBuddyModels(b []byte) map[string]bool {
	ids := map[string]bool{}
	// a bare list of entries, or an object with a "models" list, as
	// workbuddyRead in internal/agent reads both; that package cannot be
	// imported from here (it imports this one)
	var list []wbEntry
	var doc struct{ Models []wbEntry }
	if json.Unmarshal(b, &list) == nil {
		for _, e := range list {
			if e.Vendor == "magpie" && e.ID != "" {
				ids[e.ID] = true
			}
		}
	} else if json.Unmarshal(b, &doc) == nil {
		for _, e := range doc.Models {
			if e.Vendor == "magpie" && e.ID != "" {
				ids[e.ID] = true
			}
		}
	}
	return ids
}

// BuddyCallCarry is the last usage line's reply id, and the configuration
// used to leave gateway calls out, rebuilding the calls on the next
// append when that configuration changes, as the whole-file reader did.
// ModelsStamp is the digest of models.json's bytes (BuddyGatewayIDs), not
// its size and time, which a rewrite within one mtime tick at the same size
// keeps (#8273). A shard kept with the stamp of size and time it held before
// is read again once.
//
// gateway is the ids one read of the file leaves out, taken once a read
// (begin, or the first line read on from a kept shard) rather than a line,
// and never older than ModelsStamp: a models.json changed in between leaves
// ModelsStamp behind, so the next append reads the file again from the start.
// It is not kept on disk, and a clone starts without it (cloneState).
type BuddyCallCarry struct {
	Last, ModelsStamp string
	Gateway           map[string]bool
}
