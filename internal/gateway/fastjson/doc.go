// Package fastjson reads and writes request bodies' JSON without the
// copies encoding/json makes: Decode and its views share the bytes of a
// body being served (Hold), the Top and Each functions find a member
// without parsing the rest, and the Marshal functions write what
// encoding/json would, faster. It knows no API's shapes; the gateway and
// its subpackages build on it.
package fastjson
