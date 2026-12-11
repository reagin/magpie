package codex

// Ways a Codex account spends its credits, for SetCodexCreditsMode.
const (
	CreditsOn    = "on"    // in its place, the default
	CreditsFirst = "first" // before moving to another account
	CreditsLast  = "last"  // after everything else
	CreditsOff   = "off"   // never: held when a window is used up
)
