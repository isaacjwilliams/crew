package main

// What crew's sessions load of your own Claude Code setup. Without a word from
// crew, a lead, goal lead or worker would load everything your own sessions do:
// the plugins your settings enable, your personal skills and command files and
// the skills synced from claude.ai, the skills Claude Code ships, your
// user-scope MCP servers and your claude.ai connectors. Most of it is no use to
// the role, and all of it takes room in every request the session makes.
// leanSettings turns off what a role doesn't use, in the session's own
// --settings: nothing under ~/.claude changes, so your own sessions load what
// they always did.
//
// What a session gets from crew and its project is never turned off: the home's
// skills, the repo's own agents, skills, plugins and servers, and the project's
// servers from its mcp.json. Claude Code turns things off by name, so crew keeps
// anything of yours that shares a name with one of those (theirs). A project
// keeps more of yours with KEEP_LOADED. Built-in
// tools and agent types a role doesn't use are denied in its agent file and its
// settings file, which don't depend on what you've installed.

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// bundledSkills are the skills Claude Code ships (as of 2.1.328), each with the
// roles that use it; nil means no role does. Every other crew session has it
// off, and a role keeps a skill of yours by the name of one it uses. A skill
// Claude Code adds later stays on until it's listed here.
var bundledSkills = map[string][]string{
	// The implementer's exhale and its security review.
	"simplify":        {"implementer"},
	"security-review": {"implementer"},
	// Only leads publish artifacts, so only they keep the Artifact tool too
	// (enableArtifact in turnOffUnused).
	"artifact-capabilities": {"lead"},
	"artifact-design":       {"lead"},
	"artifact-diagramming":  {"lead"},
	"dataviz":               {"lead"},
	// No role uses these.
	"claude-api":               nil,
	"code-review":              nil,
	"fewer-permission-prompts": nil,
	"init":                     nil,
	"keybindings-help":         nil,
	"loop":                     nil,
	"plugin-authoring":         nil,
	"run":                      nil,
	"schedule":                 nil,
	"update-config":            nil,
	"workflow-authoring":       nil,
}

// connectorsKeep is the KEEP_LOADED name that keeps the claude.ai connectors.
// crew can only turn them off all together: it has no list of them.
const connectorsKeep = "claude.ai"

// launchSettings are the settings a session starts with, as JSON.
type launchSettings struct {
	loaded  string // what the session loads (leanSettings)
	counted string // what its fingerprint counts in their place (countedSettings)
}

// newLaunchSettings are settings for a session of role that keeps what keep
// names of yours. encode turns each of the two into JSON, once it has added
// what the session's settings end with (its environment, say).
func newLaunchSettings(settings *object, role string, keep keepList, encode func(*object) string) launchSettings {
	return launchSettings{loaded: encode(leanSettings(settings, role, keep)), counted: encode(countedSettings(settings, role, keep))}
}

// flagsAndFingerprint is the flags of a session started with flags and these settings, and
// the session's fingerprint, which counts files too.
func (s launchSettings) flagsAndFingerprint(flags, files []string) (all []string, fingerprint string) {
	with := func(settings string) []string { return slices.Concat(flags, []string{"--settings", settings}) }
	return with(s.loaded), claudecode.Fingerprint(with(s.counted), files...)
}

// keepList is the names of what a session keeps of yours.
type keepList struct {
	named  []string // what KEEP_LOADED names
	theirs []string // what shares a name with something of crew's, the project's or the repo's (theirs)
}

func (k keepList) has(name string) bool {
	return slices.Contains(k.named, name) || slices.Contains(k.theirs, name)
}

// keepsSkill is whether a session of role keeps the skill called name: k names
// it, or the role uses it.
func (k keepList) keepsSkill(role, name string) bool {
	return k.has(name) || slices.Contains(bundledSkills[name], role)
}

// keepsPlugin is whether a session keeps the plugin id, name@marketplace: k
// names it by its id or by its name.
func (k keepList) keepsPlugin(id string) bool {
	name, _, _ := strings.Cut(id, "@")
	return k.has(id) || k.has(name)
}

// workerKeeps is what a worker's session keeps of yours (claudecode.Kept). What
// its final settings say of a thing decides: crew turned it off there, or the
// project's worker-settings.json turned it on or off. A thing they don't mention
// is kept when keep names it or workers use it.
type workerKeeps struct {
	keep     keepList
	settings *object
}

func (w workerKeeps) KeepsPlugin(id string) bool {
	if enabled, listed := w.setting("enabledPlugins", id); listed {
		return enabled != false
	}
	return w.keep.keepsPlugin(id)
}

func (w workerKeeps) KeepsSkill(name string) bool {
	if override, listed := w.setting("skillOverrides", name); listed {
		return override != "off"
	}
	return w.keep.keepsSkill("implementer", name)
}

func (w workerKeeps) KeepsServer(name string) bool { return w.keep.has(name) }

func (w workerKeeps) KeepsConnectors() bool {
	if disabled, set := w.settings.get("disableClaudeAiConnectors"); set {
		return disabled == false
	}
	return w.keep.has(connectorsKeep)
}

// DeniedServers reads deniedMcpServers. Each entry there has a serverName, a
// serverCommand or a serverUrl (https://code.claude.com/docs/en/managed-mcp,
// December 2026).
func (w workerKeeps) DeniedServers() (names []string, unnamed bool) {
	denied, _ := w.settings.vals["deniedMcpServers"].([]any)
	for _, entry := range denied {
		name, named := "", false
		if server, ok := entry.(*object); ok {
			name, named = server.vals["serverName"].(string)
		}
		if named {
			names = append(names, name)
		} else {
			unnamed = true
		}
	}
	return names, unnamed
}

// setting is what the map key in the settings says of name, and whether it lists it.
func (w workerKeeps) setting(key, name string) (value any, listed bool) {
	names, ok := w.settings.vals[key].(*object)
	if !ok {
		return nil, false
	}
	return names.get(name)
}

// leanSettings is settings, the --settings of a session of role, with what
// turns off everything of yours the role doesn't use and keep doesn't name.
func leanSettings(settings *object, role string, keep keepList) *object {
	return turnOffUnused(settings, role, keep, readYourSetup())
}

// countedSettings is what the fingerprint of a session with leanSettings
// counts: the same settings as if you had no setup of your own, and the names
// in KEEP_LOADED. So a change to your setup never moves a fingerprint, and a
// change to those names always does, whether or not you have what they name.
//
// It leaves one gap: when crew, the project or its repo adds something that
// shares a name with one of yours, a fresh session would load it, but the
// fingerprint stays the same. So a session that's running keeps it off until it
// next starts fresh. Counting those shared names would depend on your setup again.
func countedSettings(settings *object, role string, keep keepList) *object {
	counted := turnOffUnused(settings, role, keep, yourSetup{})
	named := slices.Compact(slices.Sorted(slices.Values(keep.named)))
	// No setting of Claude Code's: these settings are only hashed.
	counted.set("KEEP_LOADED", strings.Join(named, " "))
	return counted
}

// turnOffUnused is settings with what turns off everything in yours, and
// everything Claude Code ships, that the role doesn't use and keep doesn't name.
// It only adds (addOnly): a value settings already has wins, and a list or map
// settings already has gains these entries.
//
// To trim a role's session, don't use Claude Code's broader switches,
// which turn off too much: disableBundledSkills also drops /simplify and
// /security-review, --strict-mcp-config drops the repo's servers (and a
// lead's projects' servers), --setting-sources drops the user's model
// and effort, and syncClaudeAiSkills: false moves the synced skills
// away.
func turnOffUnused(settings *object, role string, keep keepList, yours yourSetup) *object {
	lean := newObject()

	plugins := newObject()
	for _, id := range yours.plugins {
		if !keep.keepsPlugin(id) {
			plugins.set(id, false)
		}
	}
	off := slices.Concat(yours.skills, slices.Collect(maps.Keys(bundledSkills)))
	slices.Sort(off)
	skills := newObject()
	for _, skill := range slices.Compact(off) {
		if !keep.keepsSkill(role, skill) {
			skills.set(skill, "off")
		}
	}
	servers := []any{}
	for _, name := range yours.servers {
		if !keep.has(name) {
			server := newObject()
			server.set("serverName", name)
			servers = append(servers, server)
		}
	}
	if len(plugins.keys) > 0 {
		lean.set("enabledPlugins", plugins)
	}
	if len(skills.keys) > 0 {
		lean.set("skillOverrides", skills)
	}
	if len(servers) > 0 {
		lean.set("deniedMcpServers", servers)
	}
	if !keep.has(connectorsKeep) {
		lean.set("disableClaudeAiConnectors", true)
	}
	if role != "lead" { // see bundledSkills' artifact skills
		lean.set("enableArtifact", false)
	}
	return addOnly(settings, lean).(*object)
}

// yourSetup is what of your own Claude Code setup crew can turn off by name.
type yourSetup struct {
	plugins []string // the plugins ~/.claude/settings.json enables, by id
	skills  []string // your personal skills and command files, and skills synced from claude.ai
	servers []string // the MCP servers ~/.claude.json gives every project
}

// readYourSetup reads your setup from ~/.claude and ~/.claude.json, the files
// your own sessions start from (both in CLAUDE_CONFIG_DIR, when it's set). A
// file that's missing or broken has nothing in it: Claude Code reports a broken
// one itself.
func readYourSetup() yourSetup {
	dir := claudeConfigDir()
	var yours yourSetup
	yours.plugins = enabledPlugins(filepath.Join(dir, "settings.json"))
	slices.Sort(yours.plugins)
	// Synced skills sit two folders down in ~/.claude/skills/synced.
	yours.skills = append(skillsOf(dir), skillsIn(filepath.Join(dir, "skills", "synced", "*"))...)
	if config, _ := readSettings(claudeGlobalConfig()); config != nil {
		if servers, ok := config.vals["mcpServers"].(*object); ok {
			yours.servers = slices.Sorted(slices.Values(servers.keys))
		}
	}
	return yours
}

// keepLoaded is what a worker or goal lead for p keeps of yours: what the
// project's KEEP_LOADED names, and what shares a name with what the session gets
// from crew, the project and the repo. The project's servers come from its
// mcp.json, since the launch writes them to mcp.local.json only after this.
// The repo is read in its main checkout, since one project's settings serve
// every worktree: a server only a task's branch adds is turned off there when
// you have one of the same name.
func (c *Crew) keepLoaded(p *Project) keepList {
	var servers []string
	if mcp, err := c.projectMCPServers(p.Name, p.Settings); err == nil {
		servers = mcp.keys
	}
	return keepList{named: strings.Fields(p.Settings["KEEP_LOADED"]), theirs: c.theirs(servers, p.Repo())}
}

// theirs is the names of what a session gets from crew and from repo, the repo
// it works in ("" for a lead, which has none): the home's skills, the servers crew
// gives it, and the repo's skills, the plugins its settings enable, and its
// .mcp.json and local-scope servers. Claude Code turns a plugin, skill or server
// off by its name, so turning off one of yours by one of these names would turn
// theirs off too.
func (c *Crew) theirs(servers []string, repo string) []string {
	names := slices.Concat(skillsOf(c.path(".claude")), servers)
	if repo != "" {
		names = append(names, skillsOf(filepath.Join(repo, ".claude"))...)
		for _, f := range []string{"settings.json", "settings.local.json"} {
			names = append(names, enabledPlugins(filepath.Join(repo, ".claude", f))...)
		}
		names = append(names, serversIn(filepath.Join(repo, ".mcp.json"))...)
		if config, _ := readSettings(claudeGlobalConfig()); config != nil {
			names = append(names, config.child("projects").child(repo).child("mcpServers").keys...)
		}
	}
	return names
}

// skillsOf is the names of the skills in a .claude folder: those in its skills/,
// and its commands/, whose files Claude Code loads as skills too.
func skillsOf(dir string) []string {
	return append(skillsIn(filepath.Join(dir, "skills")), commandsIn(filepath.Join(dir, "commands"))...)
}

// commandsIn is the names of the skills in dir, a commands folder, as Claude
// Code names them: a/b.md is the skill a:b, and so is a/b/SKILL.md. Like Claude
// Code, it follows links, but not into a folder it's already inside.
func commandsIn(dir string) []string {
	var names []string
	inside := map[string]bool{}
	var walk func(dir, prefix string)
	walk = func(dir, prefix string) {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || inside[real] {
			return
		}
		inside[real] = true
		defer delete(inside, real)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			name := e.Name()
			info, err := os.Stat(filepath.Join(dir, name))
			switch {
			case err != nil:
			case info.IsDir():
				walk(filepath.Join(dir, name), prefix+name+":")
			case strings.EqualFold(name, "SKILL.md") && prefix != "":
				names = append(names, strings.TrimSuffix(prefix, ":"))
			case strings.EqualFold(filepath.Ext(name), ".md"):
				names = append(names, prefix+strings.TrimSuffix(name, filepath.Ext(name)))
			}
		}
	}
	walk(dir, "")
	return names
}

// skillsIn is the names of the skills in dir: its folders with a SKILL.md.
func skillsIn(dir string) []string {
	var names []string
	found, _ := filepath.Glob(filepath.Join(dir, "*", "SKILL.md"))
	for _, f := range found {
		names = append(names, filepath.Base(filepath.Dir(f)))
	}
	return names
}

// serversIn is the names of the servers in the MCP file f, or none when f is
// broken.
func serversIn(f string) []string {
	if mcp, err := readMCPFile(f); err == nil {
		return mcp.keys
	}
	return nil
}

// enabledPlugins is the ids of the plugins the settings file f turns on.
func enabledPlugins(f string) []string {
	var ids []string
	if settings, _ := readSettings(f); settings != nil {
		if enabled, ok := settings.vals["enabledPlugins"].(*object); ok {
			for _, id := range enabled.keys {
				if enabled.vals[id] == true {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}
