package provider

import "testing"

// autoGroupsOn turns on the groups magpie finds on its own, which are off
// until the user turns them on, for a test of them.
func autoGroupsOn(t *testing.T) {
	t.Helper()
	if err := SetAutoGroups(true); err != nil {
		t.Fatal(err)
	}
}
