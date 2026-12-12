package store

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
