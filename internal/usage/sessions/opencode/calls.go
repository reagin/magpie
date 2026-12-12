package opencode

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// GatewayProvider is whether an OpenCode provider id is magpie's gateway.
func GatewayProvider(id string) bool { return id == "magpie" || id == "dial" }

// CallList is the last listing of OpenCode's database, kept while the
// database and its WAL are as they were.
var CallList struct {
	sync.Mutex
	Stamp string
	Files []store.File
}

// Stamp is what tells OpenCode's database changed: it and its WAL's sizes
// and times.
func Stamp(path string) string {
	var b strings.Builder
	for _, p := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			fmt.Fprintf(&b, "%d:%d;", fi.Size(), fi.ModTime().UnixNano())
		} else {
			b.WriteString("-;")
		}
	}
	return path + "|" + b.String()
}

// ocCallDBs are the databases open for reading calls: a source is read on
// its own (ReadCallSource), and many at once, so a handle is shared and
// closed once nothing has used it for a while.
var ocCallDBs = struct {
	sync.Mutex
	m map[string]*ocCallHandle
}{m: map[string]*ocCallHandle{}}

type ocCallHandle struct {
	db    *sql.DB
	users int
	idle  *time.Timer
}

const ocCallIdle = 10 * time.Second

func WithCallDB(path string, fn func(*sql.DB)) bool {
	ocCallDBs.Lock()
	h := ocCallDBs.m[path]
	if h == nil {
		db, err := provider.OpenReadOnly(path)
		if err != nil {
			ocCallDBs.Unlock()
			return false
		}
		db.SetMaxOpenConns(4)
		h = &ocCallHandle{db: db}
		ocCallDBs.m[path] = h
	}
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	h.users++
	ocCallDBs.Unlock()
	defer func() {
		ocCallDBs.Lock()
		defer ocCallDBs.Unlock()
		if h.users--; h.users > 0 {
			return
		}
		h.idle = time.AfterFunc(ocCallIdle, func() {
			ocCallDBs.Lock()
			defer ocCallDBs.Unlock()
			if h.users == 0 && ocCallDBs.m[path] == h {
				h.db.Close()
				delete(ocCallDBs.m, path)
			}
		})
	}()
	fn(h.db)
	return true
}

// ResetCalls forgets the listing and closes the handles nothing is using.
func ResetCalls() {
	CallList.Lock()
	CallList.Stamp, CallList.Files = "", nil
	CallList.Unlock()
	ocCallDBs.Lock()
	defer ocCallDBs.Unlock()
	for p, h := range ocCallDBs.m {
		if h.users == 0 {
			if h.idle != nil {
				h.idle.Stop()
			}
			h.db.Close()
			delete(ocCallDBs.m, p)
		}
	}
}

// ErrorOf is the kind and message of a reply's error: OpenCode's
// {name, data: {message}}, or OpenCode 2's {type, message}.
func ErrorOf(raw json.RawMessage) (kind, text string) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", ""
	}
	var e struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		Message string `json:"message"`
		Data    struct {
			Message string `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return "unknown", ""
	}
	kind = e.Name
	if kind == "" {
		kind = e.Type
	}
	if kind == "" {
		kind = "unknown"
	}
	text = e.Data.Message
	if text == "" {
		text = e.Message
	}
	return kind, text
}
