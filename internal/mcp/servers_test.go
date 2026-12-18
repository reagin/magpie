package mcp

import (
	"slices"
	"testing"
)

// A tool switched on or off is the one change made to the server: two
// switched one after the other both hold, and switching one back leaves
// the other as it was.
func TestSetToolOnChangesOneTool(t *testing.T) {
	s := Server{Name: "switches", Transport: "http", URL: "https://example.com/mcp", DisabledTools: []string{"a"}}
	if err := Put(s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Remove(s.Name) })
	off := func() []string {
		ss, _ := List()
		for _, x := range ss {
			if x.Name == s.Name {
				return x.DisabledTools
			}
		}
		return nil
	}
	if err := SetToolOn(s.Name, "b", false); err != nil {
		t.Fatal(err)
	}
	if err := SetToolOn(s.Name, "c", false); err != nil {
		t.Fatal(err)
	}
	if got := off(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("off: %v", got)
	}
	if err := SetToolOn(s.Name, "a", true); err != nil {
		t.Fatal(err)
	}
	if got := off(); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("a on: %v", got)
	}
	if err := SetToolOn("nothing", "a", true); err == nil {
		t.Fatal("a server there is not")
	}
}
