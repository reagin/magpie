package gateway

import (
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

var (
	// Claude Code: "Contents of /path/CLAUDE.md (project instructions, …):"
	contentsOf = lazyre.New(`(?m)^Contents of (\S.*?) \(([^()\n]*(?:\([^()\n]*\)[^()\n]*)*)\):[ \t]*$`)
	// OpenCode: "Instructions from: /path/AGENTS.md"
	instructionsFrom = lazyre.New(`(?m)^Instructions from: (\S.*?)[ \t]*$`)
	// Codex: "# AGENTS.md instructions for /path"
	agentsFor = lazyre.New(`^# (\S+\.md) instructions for (\S.*?)[ \t]*\n`)
	// Pi: "## /path/AGENTS.md" under its "# Project Context" header
	piFile  = lazyre.New(`(?m)^## (\S.*?[/\\](?:AGENTS|CLAUDE)\.(?:md|MD))[ \t]*$`)
	leadTag = lazyre.New(`^\s*<([a-zA-Z_][\w -]{0,40})>`)
)

// memoryTag says whose an instruction file is from how the agent
// describes it, or its path.
func memoryTag(path, desc string) string {
	d := strings.ToLower(desc)
	switch {
	case strings.Contains(d, "user's") || strings.Contains(d, "global"):
		return "user"
	case strings.Contains(d, "local"):
		return "local"
	case strings.Contains(d, "auto-memory") || strings.Contains(d, "memory"):
		return "memory"
	case d != "":
		return "project"
	}
	if strings.Contains(path, "/.claude/") || strings.Contains(path, "/.codex/") || strings.Contains(path, "/.config/") ||
		strings.Contains(path, "/.pi/") {
		return "user"
	}
	return "project"
}

// splitMemory takes the instruction files out of a text: each is added as
// memory, and what is left is returned.
func (b *promptBuilder) splitMemory(text string) string {
	type section struct {
		at, body    int
		path, desc  string
		openCodeish bool
		pi          bool
	}
	var ss []section
	for _, m := range contentsOf.FindAllStringSubmatchIndex(text, -1) {
		ss = append(ss, section{at: m[0], body: m[1], path: text[m[2]:m[3]], desc: text[m[4]:m[5]]})
	}
	for _, m := range instructionsFrom.FindAllStringSubmatchIndex(text, -1) {
		ss = append(ss, section{at: m[0], body: m[1], path: text[m[2]:m[3]], openCodeish: true})
	}
	if strings.Contains(text, piContext) {
		for _, m := range piFile.FindAllStringSubmatchIndex(text, -1) {
			ss = append(ss, section{at: m[0], body: m[1], path: text[m[2]:m[3]], pi: true})
		}
	}
	if len(ss) == 0 {
		return text
	}
	slices.SortFunc(ss, func(a, b section) int { return a.at - b.at })
	var rest strings.Builder
	rest.WriteString(text[:ss[0].at])
	for i, s := range ss {
		end := len(text)
		if i+1 < len(ss) {
			end = ss[i+1].at
		}
		chunk := text[s.at:end]
		// a reminder's closing tag and what follows it aren't the file's
		if j := strings.Index(chunk, "</system-reminder>"); j >= 0 {
			rest.WriteString(chunk[j:])
			chunk = chunk[:j]
		}
		// Pi's skills and closing lines after its last file aren't the file's
		if s.pi {
			if j := piFileEnd(chunk); j < len(chunk) {
				rest.WriteString("\n" + strings.TrimLeft(chunk[j:], "\n"))
				chunk = chunk[:j]
			}
		}
		b.add(PartMemory, s.path, memoryTag(s.path, s.desc), tokensOf(chunk), txt("", chunk))
	}
	return rest.String()
}

// piContext heads the instruction files Pi puts in its system prompt,
// each under "## <path>", before its skills and its closing date and
// working directory lines.
const piContext = "# Project Context\n\nProject-specific instructions and guidelines:\n\n"

// piFileEnd is where a Pi instruction file's text ends: at Pi's skills,
// or its closing lines.
func piFileEnd(chunk string) int {
	end := len(chunk)
	if j := strings.Index(chunk, skillsBlockLead); j >= 0 {
		end = j
	}
	if m := skillsBlock.FindStringIndex(chunk); m != nil && m[0] < end {
		end = m[0]
	}
	if j := strings.Index(chunk, "\nCurrent date: "); j >= 0 && j < end {
		end = j
	}
	return end
}

// skillsList heads the skills Claude Code lists, in its own prompt or a
// reminder; the list runs to the next blank line.
const skillsList = "The following skills are available for use with the Skill tool:"

// skillsBlock holds the skills of Pi and other agents on the Agent Skills
// standard (agentskills.io): <skill> entries in an <available_skills>
// block, after a paragraph on how to load them.
const (
	skillsBlockEnd = "</available_skills>"
	// Pi's paragraph before the block
	skillsBlockLead = "The following skills provide specialized instructions"
)

// skillsBlock opens the block, on a line of its own, so prose naming the
// tag isn't taken for one.
var skillsBlock = lazyre.New(`(?m)^[ \t]*<available_skills>[ \t]*$`)

// splitSkills takes the lists of skills out of a text, as skills, and
// returns what is left.
func (b *promptBuilder) splitSkills(text, role string) string {
	return b.splitSkillsBlock(b.splitSkillsList(text, role), role)
}

// splitSkillsBlock takes an <available_skills> block, and the paragraph
// leading it, out of a text.
func (b *promptBuilder) splitSkillsBlock(text, role string) string {
	m := skillsBlock.FindStringIndex(text)
	if m == nil {
		return text
	}
	at := m[0]
	n := strings.Index(text[at:], skillsBlockEnd)
	if n < 0 {
		return text
	}
	end := at + n + len(skillsBlockEnd)
	// the paragraph before the block, when it is about the skills
	before := strings.TrimRight(text[:at], "\n")
	lead := 0
	if p := strings.LastIndex(before, "\n\n"); p >= 0 {
		lead = p + 2
	}
	if strings.HasPrefix(before[lead:], skillsBlockLead) {
		at = lead
	}
	b.add(PartSkills, "skills", "skills", tokensOf(text[at:end]), txt(role, text[at:end]))
	head := strings.TrimRight(text[:at], "\n")
	tail := strings.TrimLeft(text[end:], "\n")
	switch {
	case head == "":
		return b.splitSkillsBlock(tail, role)
	case tail == "":
		return head
	}
	return head + "\n\n" + b.splitSkillsBlock(tail, role)
}

// splitSkillsList takes Claude Code's list of skills out of a text.
func (b *promptBuilder) splitSkillsList(text, role string) string {
	at := strings.Index(text, skillsList)
	if at < 0 {
		return text
	}
	body := text[at+len(skillsList):]
	items := strings.TrimLeft(body, "\n")
	end := len(text)
	if j := strings.Index(items, "\n\n"); j >= 0 {
		end -= len(items) - j
	}
	list := text[at:end]
	b.add(PartSkills, "skills", "skills", tokensOf(list), txt(role, list))
	return text[:at] + strings.TrimLeft(text[end:], "\n")
}

// harnessName names a system or developer text by its leading tag, or
// what it is.
func harnessName(text, fallback string) string {
	if m := leadTag.FindStringSubmatch(text); m != nil {
		return strings.TrimSpace(m[1])
	}
	if strings.HasPrefix(text, "# Environment") {
		return "environment"
	}
	return fallback
}

// systemText adds the agent's own prompt, with the instruction files in
// it taken out as memory.
func (b *promptBuilder) systemText(text, name string) {
	rest := b.splitSkills(b.splitMemory(text), "system")
	if strings.HasPrefix(strings.TrimSpace(rest), "<skills_instructions>") {
		b.add(PartSkills, "skills", "skills", tokensOf(rest), txt("system", rest))
		return
	}
	if strings.TrimSpace(rest) == "" {
		return
	}
	b.add(PartSystem, harnessName(rest, name), "", tokensOf(rest), txt("system", rest))
}

// userText adds a user's text: an instruction file or reminder the agent
// put in as the user, or what the user said. It says which.
func (b *promptBuilder) userText(text string) (said bool) {
	t := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(t, "<system-reminder>"):
		rest := b.splitSkills(b.splitMemory(t), "user")
		rest = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(rest), "<system-reminder>"), "</system-reminder>"))
		if rest != "" {
			b.add(PartMemory, "reminders", "reminder", tokensOf(rest), txt("user", rest))
		}
		return false
	case agentsFor.MatchString(t):
		m := agentsFor.FindStringSubmatch(t)
		path := strings.TrimRight(m[2], "/") + "/" + m[1]
		b.add(PartMemory, path, "project", tokensOf(t), txt("user", t))
		return false
	case strings.HasPrefix(t, "<environment_context>") || strings.HasPrefix(t, "<user_instructions>") ||
		strings.HasPrefix(t, "<turn_aborted>") || strings.HasPrefix(t, "<user_shell_command>"):
		b.add(PartSystem, harnessName(t, "context"), "", tokensOf(t), txt("user", t))
		return false
	}
	b.chat(tokensOf(text), txt("user", text))
	return true
}
