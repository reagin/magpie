package antigravity

import "strings"

// antigravityEffortWords are the effort words of Antigravity's ids and the
// level each is, longest first.
var antigravityEffortWords = []struct{ word, level string }{
	{"extra-high", "xhigh"}, {"extra-low", "minimal"}, {"xhigh", "xhigh"}, {"minimal", "minimal"},
	{"low", "low"}, {"medium", "medium"}, {"high", "high"},
}

// SplitAntigravityID is an id's family and the level its effort word
// says, "" when it has none.
func SplitAntigravityID(id string) (family, effort string) {
	for _, e := range antigravityEffortWords {
		if b, ok := strings.CutSuffix(id, "-"+e.word); ok && b != "" {
			return b, e.level
		}
	}
	return id, ""
}

// EffortFamily is the model an id with an effort word after it is a level
// of ("gemini-3.8-flash-medium" is gemini-3.8-flash), and the id itself
// when it has none.
func EffortFamily(id string) string {
	f, _ := SplitAntigravityID(id)
	return f
}

// NameEffort is the level a name's last words in brackets say
// ("Gemini 3.7 Flash (High)" is high), and the name without them.
func NameEffort(name string) (string, string) {
	open := strings.LastIndex(name, " (")
	if open < 0 || !strings.HasSuffix(name, ")") {
		return name, ""
	}
	var level string
	switch strings.ToLower(name[open+2 : len(name)-1]) {
	case "minimal", "extra low":
		level = "minimal"
	case "low":
		level = "low"
	case "medium":
		level = "medium"
	case "high":
		level = "high"
	case "extra high", "xhigh":
		level = "xhigh"
	default:
		return name, ""
	}
	return strings.TrimSpace(name[:open]), level
}

// NameSpells is whether a name, without the level in brackets,
// is the id's family written out: "Gemini 3.5 Flash Lite" spells
// gemini-3.5-flash-lite, "Gemini 3.7 Flash (Low)" gemini-3.7-flash-low;
// "Gemini 3.5 Flash Lite" doesn't spell gemini-2.5-flash.
func NameSpells(name, id string) bool {
	n, _ := NameEffort(name)
	n = strings.Join(strings.Fields(n), "-")
	return n != "" && strings.EqualFold(n, EffortFamily(id))
}

// EnumNames is whether Antigravity's enum for a model names that
// id itself (MODEL_GOOGLE_GEMINI_2_5_FLASH is gemini-2.5-flash); the
// models it names for themselves have placeholders (MODEL_PLACEHOLDER_M198).
func EnumNames(enum, id string) bool {
	e, ok := strings.CutPrefix(enum, "MODEL_GOOGLE_")
	return ok && e != "" && strings.EqualFold(e, strings.NewReplacer("-", "_", ".", "_").Replace(id))
}
