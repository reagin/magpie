package daylog

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"hash/maphash"
	"io"
	"os"
	"strings"

	"github.com/yetone/magpie/internal/platform/steady"
)

// Gzip gzips a day's file into its .gz. A day gzipped already keeps its
// .gz, the file's records going after its own as a gzip member of their
// own (read back as one stream): a record that began before midnight and
// was done after the first prune past it is written to its day's file
// again. A record in the .gz already, from a file added and left behind
// (magpie stopped before removing it), isn't added again. A .gz cut
// short, or ending in a record cut short (an older magpie stopped, or the
// disk filled, as it or its file was written), is written anew from its
// whole records and the file's when the file has a record to add: after
// the break the file's records couldn't be read, and after a record cut
// short the first of them would join it. A last record whole but for its
// newline is kept. The .gz is read a record at a time, never held whole
// unzipped; it is replaced whole, never seen half written, and the file
// goes once its records are in. A .gz that can't be read from disk is
// left as it is, and the file with it, for a later prune.
func Gzip(path string) {
	src, err := os.Open(path)
	if err != nil {
		return
	}
	defer src.Close()
	gzPath := path + ".gz"
	var old *os.File
	if f, err := os.Open(gzPath); err == nil {
		defer f.Close()
		if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
			old = f
		}
	} else if !os.IsNotExist(err) {
		return
	}
	// the file's records, each true once the .gz is seen to have it: a set
	// of their hashes, 8 bytes a record, never the records themselves (a
	// day's file was read whole into memory, and a 7 GB one took a 1.6 GB
	// host down, tsingchao on X)
	in := map[uint64]bool{}
	whole := true // the .gz, if there is one, can have records go after it
	if old != nil {
		eachLine(src, func(l []byte) { in[lineKey(l)] = false })
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return
		}
		whole = gzLines(old, func(l []byte) {
			k := lineKey(l)
			if _, ok := in[k]; ok {
				in[k] = true
			}
		})
	}
	// the new .gz is written beside the old one and renamed over it; made
	// at the first record to add, so a day with none leaves the .gz alone
	tmp := path + ".gz.tmp"
	var out *os.File
	var z *gzip.Writer
	fail := func() {
		if out != nil {
			out.Close()
			os.Remove(tmp)
		}
	}
	nl := []byte{'\n'}
	open := func() bool {
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return false
		}
		out = f
		if old != nil {
			if _, err := old.Seek(0, io.SeekStart); err != nil {
				return false
			}
			if whole {
				if _, err := io.Copy(out, old); err != nil {
					return false
				}
			}
		}
		z = gzip.NewWriter(out)
		if !whole {
			gzLines(old, func(l []byte) { z.Write(l); z.Write(nl) }) // written anew, its whole records first
		}
		return true
	}
	added, ok := false, true
	eachLine(src, func(l []byte) {
		if !ok || in[lineKey(l)] {
			return
		}
		if z == nil && !open() {
			ok = false
			return
		}
		z.Write(l)
		z.Write(nl)
		added = true
	})
	if !ok {
		fail()
		return
	}
	// closed before the rename and the remove: Windows holds an open file
	src.Close()
	if old != nil {
		old.Close()
	}
	if added {
		if z.Close() != nil || out.Sync() != nil || out.Close() != nil || steady.Rename(tmp, gzPath) != nil {
			fail()
			os.Remove(tmp)
			return
		}
	}
	os.Remove(path)
}

// lineKey is what a record is remembered by when a day's file is set
// against its .gz.
func lineKey(l []byte) uint64 { return maphash.Bytes(lineSeed, l) }

var lineSeed = maphash.MakeSeed()

// eachLine calls f with each non-blank line of r, trimmed, one line in
// memory at a time.
func eachLine(r io.Reader, f func([]byte)) {
	br := bufio.NewReaderSize(r, 256<<10)
	var long []byte // a line longer than the buffer, kept across reads
	for {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			long = append(long, line...)
			continue
		}
		if len(long) > 0 {
			long = append(long, line...)
			line = long
		}
		if l := bytes.TrimSpace(line); len(l) > 0 {
			f(l)
		}
		long = long[:0]
		if err != nil {
			return
		}
	}
}

// gzLines calls f with each record of a day's .gz in turn, a last record
// whole but for its newline among them and one cut short left out. It
// says whether the .gz read to its end, its last record ending in a
// newline: what a gzip member added after it needs to be read.
func gzLines(gz io.Reader, f func([]byte)) bool {
	z, err := gzip.NewReader(gz)
	if err != nil {
		return false
	}
	r := bufio.NewReader(z)
	for {
		line, err := r.ReadBytes('\n')
		l := bytes.TrimSpace(line)
		if err != nil {
			if len(l) > 0 && json.Valid(l) {
				f(l)
			}
			return err == io.EOF && len(l) == 0
		}
		if len(l) > 0 {
			f(l)
		}
	}
}

// Read calls f with each line of a day's file.
func Read(path string, f func([]byte) bool) { ReadFrom(path, 0, f) }

// ReadFrom calls f with each line of a day's file from byte off of a
// .jsonl, a line's start.
func ReadFrom(path string, off int64, f func([]byte) bool) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	if off > 0 {
		if _, err := file.Seek(off, io.SeekStart); err != nil {
			return
		}
	}
	var r io.Reader = file
	if strings.HasSuffix(path, ".gz") {
		z, err := gzip.NewReader(file)
		if err != nil {
			return
		}
		defer z.Close()
		r = z
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			if !f(line) {
				return
			}
		}
	}
}
