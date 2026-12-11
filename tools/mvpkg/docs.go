package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// checkDocs checks that the folders the docs name are there: each one in
// README's directory tree, and each package docs/architecture.md's layer
// table gives as existing (not after "计划中"). root is the repository's.
func checkDocs(root string) {
	var problems []string
	checked := 0
	exists := func(rel, from string) {
		checked++
		if fi, err := os.Stat(filepath.Join(root, rel)); err != nil || !fi.IsDir() {
			problems = append(problems, fmt.Sprintf("%s names %s, which isn't there", from, rel))
		}
	}

	// README's tree: two spaces a level, a line's folders before the gap
	// that starts its description
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		fail("%v", err)
	}
	text := string(readme)
	i := strings.Index(text, "## 目录结构")
	if i < 0 {
		fail("README has no 目录结构")
	}
	block := text[i:]
	block = block[strings.Index(block, "```text")+len("```text"):]
	block = block[:strings.Index(block, "```")]
	var stack []string
	for _, line := range strings.Split(block, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		level := indent / 2
		head := strings.TrimSpace(line)
		if j := strings.Index(head, "  "); j >= 0 {
			head = head[:j]
		}
		var dirs []string
		for _, f := range strings.Fields(head) {
			if strings.HasSuffix(f, "/") {
				dirs = append(dirs, strings.TrimSuffix(f, "/"))
			}
		}
		if len(dirs) == 0 {
			continue
		}
		if level > len(stack) {
			level = len(stack)
		}
		stack = stack[:level]
		for _, d := range dirs {
			exists(filepath.Join(append(append([]string{}, stack...), d)...), "README 目录结构")
		}
		if len(dirs) == 1 {
			stack = append(stack, dirs[0])
		} else {
			stack = append(stack, "") // a line of several is never a parent
		}
	}

	// the architecture guide's layer table: internal/ packages
	guide, err := os.ReadFile(filepath.Join(root, "docs", "architecture.md"))
	if err != nil {
		fail("%v", err)
	}
	g := string(guide)
	g = g[strings.Index(g, "## 1."):]
	g = g[:strings.Index(g, "\n## 2.")]
	ticks := regexp.MustCompile("`([a-z][a-z/]*)`")
	for _, line := range strings.Split(g, "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 2 {
			continue
		}
		cell := cells[1]
		if j := strings.Index(cell, "计划中"); j >= 0 {
			cell = cell[:j]
		}
		for _, m := range ticks.FindAllStringSubmatch(cell, -1) {
			exists(filepath.Join("internal", strings.TrimSuffix(m[1], "/")), "docs/architecture.md 分层表")
		}
	}
	fmt.Printf("docs: %d folders checked\n", checked)
	if len(problems) > 0 {
		fmt.Println(strings.Join(problems, "\n"))
		os.Exit(1)
	}
}
