//go:build goexperiment.jsonv2

package jsonstd

// BadByte is what encoding/json writes in a string for each byte that
// isn't UTF-8: U+FFFD itself.
const BadByte = "\uFFFD"

// RawSepsEscaped says whether encoding/json escapes U+2028 and U+2029 in
// a json.RawMessage when it isn't escaping HTML. It always escapes them
// when it is, and always in a string.
const RawSepsEscaped = true
