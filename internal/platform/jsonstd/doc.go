// Package jsonstd states how the encoding/json this binary is built with
// writes what magpie's own JSON writers must write byte for byte. They
// stand in for json.Marshal on long bodies, and a body written by one
// and then by the other has to come out the same, or an upstream's
// prompt cache misses.
//
// From Go 1.27, encoding/json is built on json/v2 unless the build sets
// GOEXPERIMENT=nojsonv2, and it writes two things differently from the
// encoder before it: a byte that isn't UTF-8, and U+2028 and U+2029 in
// a json.RawMessage. The build tag goexperiment.jsonv2 picks which.
package jsonstd
