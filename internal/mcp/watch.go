package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// hubGen counts the changes of what the router gives: mcp.json saved, a
// sign-in, a server's tools listed other than before.
var hubGen atomic.Int64

// Version changes whenever a list the router gives may have: mcp.json as
// it is, and hubGen. The gateway's event stream (hubEvents) tells its
// clients their tools changed when it does.
func (theHub) Version() string {
	gen := hubGen.Load()
	p := Path()
	fi, err := os.Stat(p)
	hubRead.Lock()
	defer hubRead.Unlock()
	if err != nil || hubRead.fi == nil || hubRead.p != p || !os.SameFile(fi, hubRead.fi) || fi.Size() != hubRead.fi.Size() || !fi.ModTime().Equal(hubRead.fi.ModTime()) {
		h := fnv.New64a()
		b, _ := os.ReadFile(p)
		h.Write(b)
		hubRead.sum, hubRead.v = h.Sum64(), ""
		hubRead.fi, hubRead.p = nil, p
		if err == nil {
			hubRead.fi = fi
		}
	}
	if hubRead.v == "" || hubRead.gen != gen {
		hubRead.v, hubRead.gen = fmt.Sprintf("%x.%d", hubRead.sum, gen), gen
	}
	return hubRead.v
}

// hubRead is mcp.json's last read for the Version, kept while the file is
// the same one (it is written by a rename, so a save is another file) with
// the same size and time: the Version is asked every 2s while a client
// holds the router's event stream.
var hubRead struct {
	sync.Mutex
	p   string
	fi  os.FileInfo
	sum uint64
	gen int64
	v   string
}

// sameTools is whether two lists of a server's tools are the same.
func sameTools(a, b []map[string]json.RawMessage) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

// changed is the server saying its tools changed: they are listed again
// now, and the router's clients are told if they did (tools).
func (b *backend) changed() {
	b.relist()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hubRelistWait)
		defer cancel()
		_, _ = b.tools(ctx)
	}()
}

// hubRelistWait is how long a list asked for after a server said its
// tools changed may take.
var hubRelistWait = 40 * time.Second
