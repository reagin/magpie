package fastjson

import (
	"bytes"
	"encoding/json"
)

// IsNull is whether raw is JSON null, spaces around it allowed.
func IsNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// IsEmptyObject is whether raw is an object with no members: {} with
// only spaces in and around it.
func IsEmptyObject(raw []byte) bool {
	b := Trim(raw)
	if len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return false
	}
	return len(Trim(b[1:len(b)-1])) == 0
}
