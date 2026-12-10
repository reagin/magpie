package pii

// translated says magpie runs under Rosetta, an Intel build on Apple
// silicon, and emulated under Windows on Arm's x64 emulation: neither, in
// the Linux container this gateway runs in. Tests replace them.
var (
	translated = func() bool { return false }
	emulated   = func() bool { return false }
)
