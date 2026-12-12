package store

import (
	"bufio"
	"errors"
	"io"
)

// EachLine tells fn each line of a session file, a packed one unpacked.
func EachLine(path string, fn func([]byte)) error {
	f, err := OpenLines(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			fn(b)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
