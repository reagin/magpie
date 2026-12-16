package failwords

// demanded says an error's words (failwords.Of) are the vendor too busy
// for anyone just now (failwords.Demand), and say nothing of a balance or
// an allowance spent (failwords.Broke, failwords.SpentSaid). Words in a
// link don't count.
func Demanded(w []byte) bool {
	w = URL.ReplaceAll(w, nil)
	return Demand.Match(w) && !Broke.Match(w) && !SpentSaid.Match(w)
}
