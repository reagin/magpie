package sessions

import "github.com/yetone/magpie/internal/usage/sessions/store"

// markTail is the tail of a file read up to off, its first size bytes the
// ones read and to be found again.
func markTail(path string, off, skip, size int64) *store.Tail {
	head := store.HeadOf(path)
	if int64(len(head)) > size {
		head = head[:size]
	}
	h := store.PrefixHash(path, size)
	if h == (store.Digest{}) && size > 0 {
		return nil
	}
	return &store.Tail{Off: off, Skip: skip, Size: size, Head: store.HeadDigest(head), HeadSize: len(head), Hash: h}
}
