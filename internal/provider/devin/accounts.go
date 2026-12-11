package devin

import "path/filepath"

// CredentialsAt is where an account's credentials.toml is: the CLI's
// own for home "", else the one in magpie's home.
func CredentialsAt(home string) string {
	if home == "" {
		return CredentialsPath()
	}
	return filepath.Join(home, "devin", "credentials.toml")
}
