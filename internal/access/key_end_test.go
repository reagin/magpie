package access

import (
	"strings"
	"testing"
	"time"
)

// A key handed to a friend is made with its limits, end and requests at
// once, so it is never out without them. Its list saved whole keeps each
// window's start, so raising a cap doesn't count the friend's use again,
// and past its end it is refused but stays listed, to be given a later
// end, which an issued key isn't.
func TestKeyForAFriend(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	advance := clockAt(t, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	end := Now().Add(30 * 24 * time.Hour)
	secret, err := Update("add-key", Change{Name: "Friend", Expires: &end, MaxConcurrency: 2, Limits: []Limit{
		{Period: "total", Cost: 10},
		{Period: "hours", Hours: 5, Tokens: 2_000_000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := List()
	k := keys[len(keys)-1]
	if len(k.Limits()) != 2 || !k.Expires.Equal(end) || !k.Renewable || k.MaxConcurrency != 2 {
		t.Fatalf("made as %+v", k)
	}
	started := k.Limit.Since

	// a day on, the total cap raised and the hours cycle changed: the
	// total keeps its start, the new cycle starts now
	advance(24 * time.Hour)
	if _, err := Update("limits-key", Change{Key: k.ID, Limits: []Limit{
		{Period: "total", Cost: 20},
		{Period: "hours", Hours: 6, Tokens: 2_000_000},
	}}); err != nil {
		t.Fatal(err)
	}
	k = keyByID(t, k.ID)
	if ls := k.Limits(); len(ls) != 2 || ls[0].Cost != 20 || !ls[0].Since.Equal(started) || !ls[1].Since.Equal(Now()) {
		t.Fatalf("saved as %+v %+v", ls[0], ls[1])
	}
	if _, err := Update("limits-key", Change{Key: k.ID, Limits: []Limit{{Period: "day"}}}); err == nil || !strings.Contains(err.Error(), "caps tokens or cost") {
		t.Fatal("a limit with no cap was taken:", err)
	}

	// past its end: refused, still listed a day on, and renewed
	advance(30 * 24 * time.Hour)
	if _, ok := Authenticate(secret); ok {
		t.Fatal("a key past its end was let in")
	}
	if _, err := Prune(); err != nil {
		t.Fatal(err)
	}
	later := Now().Add(7 * 24 * time.Hour)
	if _, err := Update("expires-key", Change{Key: k.ID, Expires: &later}); err != nil {
		t.Fatal(err)
	}
	if _, ok := Authenticate(secret); !ok {
		t.Fatal("a renewed key was refused")
	}
	if _, err := Update("expires-key", Change{Key: k.ID}); err != nil || !keyByID(t, k.ID).Expires.IsZero() {
		t.Fatal("the end was not taken away:", err)
	}

	issued, err := IssueKey(Issue{Name: "sandbox", TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Update("expires-key", Change{Key: issued.ID, Expires: &later}); err == nil {
		t.Fatal("an issued key's end was moved")
	}
}
