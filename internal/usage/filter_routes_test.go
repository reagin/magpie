package usage

import "testing"

// A session's requests are those that named it, by the agent's own header
// where X-Magpie-Session overrode it too, and the requests the gateway
// found it in that named none (Routes): no other.
func TestFilterKeepsASessionsRequests(t *testing.T) {
	f := Filter{Session: "s1", Routes: "7,9"}
	for _, c := range []struct {
		name string
		r    Record
		want bool
	}{
		{"named", Record{Session: "s1"}, true},
		{"named by its agent", Record{Session: "mine", NativeSession: "s1"}, true},
		{"found by the gateway", Record{RouteID: 9}, true},
		{"another route", Record{RouteID: 8}, false},
		{"another session", Record{Session: "s2", RouteID: 1}, false},
	} {
		if got := f.keeps(c.r); got != c.want {
			t.Errorf("%s: kept %v, want %v", c.name, got, c.want)
		}
	}
	if !(Filter{}).keeps(Record{Session: "s2"}) {
		t.Error("no session asked: a session's request left out")
	}
}
