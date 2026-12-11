package devin

import (
	"encoding/binary"
	"net/http"
	"time"
)

// UsageVersion is the CLI version Devin's API is asked as.
const UsageVersion = "3000.11.3"

var ImagesClient = &http.Client{Timeout: 15 * time.Second}

const ModelConfigsRPC = "/exa.api_server_pb.ApiServerService/GetCliModelConfigs"

// ParseModelConfigs reads GetCliModelConfigsResponse: its
// client_model_configs (1), each a ClientModelConfig with its model_uid (22)
// and supports_images (5), a bool proto3 leaves out when false — as Devin
// leaves it out for GLM, DeepSeek, Inkling and Nemotron.
func ParseModelConfigs(b []byte) map[string]bool {
	out := map[string]bool{}
	for _, f := range devinFields(b) {
		if f.num != 1 || f.wire != 2 {
			continue
		}
		uid, images := "", false
		for _, g := range devinFields(f.data) {
			switch {
			case g.num == 22 && g.wire == 2:
				uid = string(g.data)
			case g.num == 5 && g.wire == 0:
				images = g.n != 0
			}
		}
		if uid != "" {
			out[uid] = images
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// WithImages is families with what Devin said of each variant's images
// on it; a variant Devin didn't name is left unsaid.
func WithImages(families []Family, images map[string]bool) []Family {
	if len(images) == 0 {
		return families
	}
	for i := range families {
		for j, m := range families[i].Models {
			if v, ok := images[m.ID]; ok {
				families[i].Models[j].ImageInput = &v
			}
		}
	}
	return families
}

// Images is whether the family takes images, as its variants Devin named
// all say; nil when they say different things or none was named.
func (f Family) Images() *bool {
	var said *bool
	for _, m := range f.Models {
		if m.ImageInput == nil {
			continue
		}
		if said != nil && *said != *m.ImageInput {
			return nil
		}
		v := *m.ImageInput
		said = &v
	}
	return said
}

// PB is a protobuf message being written.
type PB []byte

func (b PB) Bytes(num int, v []byte) PB {
	b = binary.AppendUvarint(b, uint64(num<<3|2))
	return append(binary.AppendUvarint(b, uint64(len(v))), v...)
}

func (b PB) Str(num int, v string) PB { return b.Bytes(num, []byte(v)) }

type devinField struct {
	num, wire int
	n         uint64
	data      []byte
}

// devinFields reads a message's fields; a malformed tail is dropped.
func devinFields(b []byte) []devinField {
	var out []devinField
	for len(b) > 0 {
		key, k := binary.Uvarint(b)
		if k <= 0 {
			break
		}
		b = b[k:]
		f := devinField{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case 0:
			v, k := binary.Uvarint(b)
			if k <= 0 {
				return out
			}
			f.n, b = v, b[k:]
		case 1:
			if len(b) < 8 {
				return out
			}
			b = b[8:]
		case 2:
			l, k := binary.Uvarint(b)
			if k <= 0 || uint64(len(b)-k) < l {
				return out
			}
			f.data, b = b[k:k+int(l)], b[k+int(l):]
		case 5:
			if len(b) < 4 {
				return out
			}
			b = b[4:]
		default:
			return out
		}
		out = append(out, f)
	}
	return out
}
