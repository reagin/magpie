package cursor

// Protobuf and Connect framing, by hand, for the APIs magpie talks to the
// way their own CLIs do (cursor.go).

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// PB builds a protobuf message field by field.
type PB []byte

func (b PB) tag(num, wire int) PB { return binary.AppendUvarint(b, uint64(num<<3|wire)) }

func (b PB) Varint(num int, v uint64) PB { return binary.AppendUvarint(b.tag(num, 0), v) }

func (b PB) Bytes(num int, v []byte) PB {
	return append(binary.AppendUvarint(b.tag(num, 2), uint64(len(v))), v...)
}

func (b PB) Str(num int, v string) PB { return b.Bytes(num, []byte(v)) }

func (b PB) double(num int, v float64) PB {
	return binary.LittleEndian.AppendUint64(b.tag(num, 1), math.Float64bits(v))
}

// PBField is one field of a message being read.
type PBField struct {
	Num   int
	wire  int
	Value uint64 // a varint or fixed value
	Data  []byte // a length-delimited one
}

// PBFields reads a message's fields; a malformed tail is dropped.
func PBFields(b []byte) []PBField {
	var out []PBField
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		b = b[n:]
		f := PBField{Num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return out
			}
			f.Value, b = v, b[n:]
		case 1:
			if len(b) < 8 {
				return out
			}
			f.Value, b = binary.LittleEndian.Uint64(b), b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return out
			}
			f.Data, b = b[n:n+int(l)], b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return out
			}
			f.Value, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		default:
			return out
		}
		out = append(out, f)
	}
	return out
}

// ConnectFrame wraps a message as the one frame of a Connect stream.
func ConnectFrame(msg []byte) []byte {
	out := make([]byte, 5, 5+len(msg))
	binary.BigEndian.PutUint32(out[1:], uint32(len(msg)))
	return append(out, msg...)
}

// connectMsg is one frame of a Connect stream: a message, or the stream's
// end with its JSON.
type connectMsg struct {
	end  bool
	Data []byte
}

func ReadConnectFrame(r *bufio.Reader) (connectMsg, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return connectMsg{}, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > 64<<20 {
		return connectMsg{}, errors.New("a malformed stream")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return connectMsg{}, err
	}
	if head[0]&1 != 0 {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return connectMsg{}, err
		}
		if data, err = io.ReadAll(io.LimitReader(zr, 64<<20)); err != nil {
			return connectMsg{}, err
		}
	}
	return connectMsg{end: head[0]&2 != 0, Data: data}, nil
}
