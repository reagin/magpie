package main

import (
	"os"

	"golang.org/x/tools/imports"
)

// fixImports adds and drops each file's imports as goimports does.
func fixImports(paths []string) {
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			fail("%v", err)
		}
		out, err := imports.Process(path, src, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8})
		if err != nil {
			fail("%s: %v", path, err)
		}
		if string(out) != string(src) {
			os.WriteFile(path, out, 0o644)
		}
	}
}
