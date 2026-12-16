package settings

import (
	"maps"
	"slices"
	"strings"
)

// SetSessionReads changes which agents' sessions may be read, as edit
// returns it from what the file holds now (nil when not settled), so a
// save elsewhere from an older snapshot neither undoes nor brings it
// back. A settings file that can't be read is left as it is, with the
// error.
func SetSessionReads(edit func(*SessionReads) *SessionReads) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	var cur *SessionReads
	if s.SessionReads != nil {
		c := s.clone().SessionReads
		cur = c
	}
	s.SessionReads = edit(cur)
	return saveOwn(s, false, true)
}

// SetGatewayConversations changes local recording consent without overwriting
// other settings from an earlier snapshot.
func SetGatewayConversations(on bool) error {
	defer lockFile()()
	s := load()
	s.GatewayConversations = on
	return save(s, true)
}

// SetMTLS sets MTLS alone, from what the file holds now. A settings file
// that can't be read is left as it is, with the error.
func SetMTLS(on bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.MTLS = on
	return save(s, false)
}

// SetHTTPS sets HTTPS alone, from what the file holds now. A settings
// file that can't be read is left as it is, with the error.
func SetHTTPS(on bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.HTTPS = on
	return save(s, false)
}

// SetDesktopGateway sets DesktopGateway alone, from what the file holds
// now. A settings file that can't be read is left as it is, with the error.
func SetDesktopGateway(u string) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.DesktopGateway = strings.TrimSpace(u)
	return save(s, false)
}

// SetQuitNoAsk sets QuitNoAsk alone, from what the file holds now (the
// Quit question's "Don't ask again"). A settings file that can't be read
// is left as it is, with the error.
func SetQuitNoAsk(on bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.QuitNoAsk = on
	return save(s, false)
}

// SetOnTop sets OnTop alone, from what the file holds now; a file that
// can't be read is left as it is.
func SetOnTop(on bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.OnTop = on
	return save(s, false)
}

// RouterNoteMost is how many characters RouterNote keeps: a few words,
// said before every tool's description.
const RouterNoteMost = 80

// CleanRouterNote is note as RouterNote keeps it: one line, its spaces
// collapsed, RouterNoteMost characters at most.
func CleanRouterNote(note string) string {
	note = strings.Join(strings.Fields(note), " ")
	if r := []rune(note); len(r) > RouterNoteMost {
		note = strings.TrimSpace(string(r[:RouterNoteMost]))
	}
	return note
}

// SetRouterNote sets RouterNote alone, from what the file holds now. A
// settings file that can't be read is left as it is, with the error.
func SetRouterNote(note string) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.RouterNote = CleanRouterNote(note)
	return save(s, true)
}

// SetRouterAllTools sets RouterAllTools alone, from what the file holds
// now. A settings file that can't be read is left as it is, with the error.
func SetRouterAllTools(on bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.RouterAllTools = on
	return save(s, true)
}

// SetRouterNoCode sets RouterNoCode alone, from what the file holds now.
// A settings file that can't be read is left as it is, with the error.
func SetRouterNoCode(off bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.RouterNoCode = off
	return save(s, true)
}

// SetMCPTelemetry sets MCPTelemetry alone, from what the file holds now.
// A settings file that can't be read is left as it is, with the error.
func SetMCPTelemetry(on bool) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.MCPTelemetry = on
	return save(s, true)
}

// TakeStable puts UpdateChannel on Stable when no channel is set, from
// what the file holds now: a fresh install of the Stable version (the
// site's Stable download) stays on Stable. A channel already set is the
// user's, and is kept. It says whether it changed the channel. A settings
// file that can't be read is left as it is, with the error.
func TakeStable() (bool, error) {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return false, err
	}
	if s.UpdateChannel != "" {
		return false, nil
	}
	s.UpdateChannel = UpdateStable
	return true, save(s, false)
}

// EditCheckinOff changes CheckinOff alone, as edit returns it from what the
// file holds now, so a save elsewhere from an older snapshot isn't undone.
// A settings file that can't be read is left as it is, with the error.
func EditCheckinOff(edit func([]string) []string) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	off := edit(slices.Clone(s.CheckinOff))
	if len(off) == 0 {
		off = nil
	}
	s.CheckinOff = off
	return save(s, false)
}

// SetGroupDefaults sets what every routing group follows when it sets no
// value of its own (GroupSink, GroupFirstToken, GroupPatience), from what
// the file holds now, so a save elsewhere from an older snapshot isn't
// undone. A settings file that can't be read is left as it is, with the
// error.
func SetGroupDefaults(sink bool, firstToken, patience int) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	s.GroupSink, s.GroupFirstToken, s.GroupPatience = sink, firstToken, patience
	return save(s, false)
}

// EditUsageAliases changes UsageAliases alone, as edit returns them from
// what the file holds now, so a save elsewhere from an older snapshot isn't
// undone. A settings file that can't be read is left as it is, with the
// error: what it holds is unknown, not "no aliases". edit is given a copy,
// and an error from it saves nothing.
func EditUsageAliases(edit func(map[string]string) (map[string]string, error)) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	m, err := edit(maps.Clone(s.UsageAliases))
	if err != nil {
		return err
	}
	if len(m) == 0 {
		m = nil
	}
	s.UsageAliases = m
	return save(s, false)
}

// EditPluginOptions changes PluginOptions alone, as edit returns them from
// what the file holds now (provider id → option key → on), as
// EditUsageAliases does. edit is given a deep copy; an error from it, or a
// settings file that can't be read, saves nothing.
func EditPluginOptions(edit func(map[string]map[string]bool) (map[string]map[string]bool, error)) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	cp := make(map[string]map[string]bool, len(s.PluginOptions))
	for id, o := range s.PluginOptions {
		cp[id] = maps.Clone(o)
	}
	m, err := edit(cp)
	if err != nil {
		return err
	}
	for id, o := range m {
		if len(o) == 0 {
			delete(m, id)
		}
	}
	if len(m) == 0 {
		m = nil
	}
	s.PluginOptions = m
	return save(s, false)
}

// SetRedactModel turns the local masking model on or off, on its own, as
// Settings → Privacy does once the model is downloaded; off is the
// user's own (RedactModelOff), which the default never turns on again.
func SetRedactModel(on bool) error {
	defer lockFile()()
	s := load()
	s.RedactModel, s.RedactModelOff = on, !on
	return save(s, false)
}

// UseDefaultRedactModel saves name as the model on by default once it is
// downloaded (RedactModelAuto), unless the user picked one or turned it
// off in between: it says whether it did.
func UseDefaultRedactModel(name string) (bool, error) {
	defer lockFile()()
	s := load()
	if s.RedactModelName != "" || s.RedactModelOff || s.RedactModel {
		return false, nil
	}
	s.RedactModelName, s.RedactModelAuto = name, true
	return true, save(s, false)
}

// SetRedactModelDir keeps dir as the folder the local models are kept in;
// "" is magpie's cache.
func SetRedactModelDir(dir string) error {
	defer lockFile()()
	s := load()
	s.RedactModelDir = dir
	return save(s, false)
}

// SetRedactModelDevice keeps where Privacy Filter runs: "" for
// pf-serve's own pick, "cpu", or a GPU's id.
func SetRedactModelDevice(device string) error {
	defer lockFile()()
	s := load()
	s.RedactModelDevice = device
	return save(s, false)
}

// SetRedactModelName keeps the local model the user picked while it is
// off, for turning it on.
func SetRedactModelName(name string) error {
	defer lockFile()()
	s := load()
	s.RedactModelName = name
	return save(s, false)
}

// SetRedactModelScore keeps score as the local model id's threshold; 0
// is back to the model's own.
func SetRedactModelScore(id string, score float64) error {
	defer lockFile()()
	s := load()
	m := maps.Clone(s.RedactModelScore)
	if m == nil {
		m = map[string]float64{}
	}
	if score == 0 {
		delete(m, id)
	} else {
		m[id] = score
	}
	if len(m) == 0 {
		m = nil
	}
	s.RedactModelScore = m
	return save(s, false)
}

// UseRedactModel turns the local masking model on as name, the model
// the user picked, once that model is downloaded.
func UseRedactModel(name string) error {
	defer lockFile()()
	s := load()
	s.RedactModel, s.RedactModelName, s.RedactModelOff = true, name, false
	return save(s, false)
}
