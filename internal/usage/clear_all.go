package usage

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions"
)

// ClearAll removes every call magpie recorded, for the Usage page's Clear
// all: usage.jsonl and the calls kept or shared beside it, the window
// figures carried from it, the caches built from it on disk and in memory,
// and the spending counted from it, so a key's limit and a provider's
// budget count from nothing again (package budget keeps its own sums:
// budget.Forget). Who answered each conversation (answered.jsonl) is the
// gateway's state and stays, read in from the log first if it never was.
// The feed's journal stays too: the calls it had become tombstones its
// readers are told of.
func ClearAll() error {
	answeredSeed()
	var errs []error
	mu.Lock()
	if heldLog.f != nil {
		heldLog.f.Close()
		heldLog.f = nil
	}
	errs = append(errs, removeIfAny(Path()))
	mu.Unlock()
	for _, p := range []string{logDiskPath(), requestDiskPath(), heatDiskPath(), pageDiskPath(), effortDiskPath(), sourceDigestsPath()} {
		errs = append(errs, removeIfAny(p))
	}
	errs = append(errs, sessions.ClearKeptCalls())
	DropAllShared()
	errs = append(errs, forgetCarry())
	forgetSpend()
	ForgetPages()
	ForgetGatewaySessions()
	return errors.Join(errs...)
}

func removeIfAny(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// forgetCarry drops the window figures carried from the log, kept and on
// disk.
func forgetCarry() error {
	carry.Lock()
	defer carry.Unlock()
	carry.path, carry.m, carry.dirty = carryPath(), map[string]carried{}, false
	return removeIfAny(carryPath())
}

// forgetSpend drops the spending summed from the log, a key's, a
// provider's, the other computers' and the Codex models used, so each is
// read again from what is left.
func forgetSpend() {
	spendMemo.Lock()
	spendMemo.sums = map[spendSlot]spendSum{}
	spendMemo.Unlock()
	sharedSpendMemo.Lock()
	sharedSpendMemo.sums = map[spendSlot]sharedSpendSum{}
	sharedSpendMemo.Unlock()
	providerSpendMemo.Lock()
	providerSpendMemo.sums = map[spendSlot]providerSum{}
	providerSpendMemo.Unlock()
	codexUsedMemo.Lock()
	codexUsedMemo.at, codexUsedMemo.all, codexUsedMemo.byKey = time.Time{}, nil, nil
	codexUsedMemo.gen++
	codexUsedMemo.Unlock()
}
