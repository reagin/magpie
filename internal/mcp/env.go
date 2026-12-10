package mcp

import (
	"os"
	"slices"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// envRef is a reference to an environment variable in a server's headers
// or environment: ${NAME}. mcp.json keeps it as written, so a token can
// stay in the container's environment and out of the file.
var envRef = lazyre.New(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// refNames are the variables a value references.
func refNames(v string) []string {
	var out []string
	for _, m := range envRef.FindAllStringSubmatch(v, -1) {
		out = append(out, m[1])
	}
	return out
}

// expandAll is m with every reference replaced by the variable's value,
// and the variables that aren't set, sorted. The value is only in what is
// returned: never in mcp.json or a log.
func expandAll(m map[string]string) (map[string]string, []string) {
	var unset []string
	for _, v := range m {
		for _, n := range refNames(v) {
			if _, ok := os.LookupEnv(n); !ok && !slices.Contains(unset, n) {
				unset = append(unset, n)
			}
		}
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = envRef.ReplaceAllStringFunc(v, func(r string) string { return os.Getenv(r[2 : len(r)-1]) })
	}
	slices.Sort(unset)
	return out, unset
}
