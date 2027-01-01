package claude_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
)

// The check of what a project's workers load (claude.LoadsOnlyWhatsKept), on
// recordings made with a made-up user's setup, and no login.

// loadsRecordings starts the name of each directory of the check's recordings.
const loadsRecordings = "testdata/check-loads"

// madeUpSetup gives Claude Code a made-up user's setup until t ends, with one
// of each thing crew turns off that needs no claude.ai account: a skill, a
// plugin and an MCP server.
func madeUpSetup(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	const market = "plugins/crew-market"
	inDir := func(path string) string { return filepath.Join(dir, path) }
	for path, content := range map[string]string{
		".claude.json":                                     `{"mcpServers":{"crew-server":{"command":"sleep","args":["60"]}}}`,
		"skills/crew-own/SKILL.md":                         "---\nname: crew-own\ndescription: A skill of the user's\n---\nSay ok.\n",
		"settings.json":                                    `{"enabledPlugins":{"crew-plugin@crew-market":true}}`,
		"plugins/known_marketplaces.json":                  `{"crew-market":{"source":{"source":"directory","path":"` + inDir(market) + `"},"installLocation":"` + inDir(market) + `","lastUpdated":"2026-12-30T00:00:00.000Z"}}`,
		"plugins/installed_plugins.json":                   `{"version":2,"plugins":{"crew-plugin@crew-market":[{"scope":"user","installPath":"` + inDir(market+"/crew-plugin") + `","version":"1.0.0"}]}}`,
		market + "/.claude-plugin/marketplace.json":        `{"name":"crew-market","owner":{"name":"crew"},"plugins":[{"name":"crew-plugin","source":"./crew-plugin"}]}`,
		market + "/crew-plugin/.claude-plugin/plugin.json": `{"name":"crew-plugin","version":"1.0.0"}`,
		market + "/crew-plugin/skills/hello/SKILL.md":      "---\nname: hello\ndescription: The plugin's skill\n---\nSay ok.\n",
	} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
}

// turnedOff turns off all of madeUpSetup, and what needs an account, as crew's
// settings do (leanSettings).
const turnedOff = `{"disableAllHooks":true,"autoMemoryEnabled":false,"enabledPlugins":{"crew-plugin@crew-market":false},"skillOverrides":{"crew-own":"off","crew-synced":"off"},"deniedMcpServers":[{"serverName":"crew-server"}],"disableClaudeAiConnectors":true}`

// keptNames keeps what it names, of any kind, and the connectors as "connectors".
// It denies the server it names after "not ", and one by its URL as "not by URL".
type keptNames []string

func (k keptNames) KeepsPlugin(id string) bool   { return slices.Contains(k, id) }
func (k keptNames) KeepsSkill(name string) bool  { return slices.Contains(k, name) }
func (k keptNames) KeepsServer(name string) bool { return slices.Contains(k, name) }
func (k keptNames) KeepsConnectors() bool        { return slices.Contains(k, "connectors") }
func (k keptNames) DeniedServers() (names []string, unnamed bool) {
	for _, kept := range k {
		if name, denied := strings.CutPrefix(kept, "not "); denied && name != "by URL" {
			names = append(names, name)
		}
	}
	return names, slices.Contains(k, "not by URL")
}

// loadsCase is the check for a user with the skills yours whose worker keeps
// keep, on the recording of a call with madeUpSetup turned off.
func loadsCase(yours []string, keep ...string) checkCase {
	check := claude.LoadsOnlyWhatsKept(claude.Options{Unsaved: true, Settings: turnedOff},
		yours, keptNames(keep))
	return checkCase{dir: loadsRecordings, check: check, limit: checkReplayLimit}
}

// The recorded call loads skills Claude Code ships that turnedOff doesn't
// name, and passes.
func TestAWorkersCallLoadsNothingCrewTurnedOff(t *testing.T) {
	madeUpSetup(t)
	cc := loadsCase([]string{"crew-own", "crew-synced"})
	if err := cc.keeps(t, *recordings.Record); err != nil {
		t.Error(err)
	}
	const all = "the call loaded what should be off: the plugin crew-plugin, the skill crew-own, the MCP server crew-server"
	brokenCheck(t, cc, "left-on", all, func(cmd *exec.Cmd) {
		if i := slices.Index(cmd.Args, turnedOff); i >= 0 { // not the call that loads nothing of the user's
			cmd.Args[i] = `{"disableAllHooks":true,"autoMemoryEnabled":false}`
		}
	})
}

// Each thing left on fails the check by itself, unless the worker keeps it.
// Each is added to the recorded call as Claude Code lists it. The personal skill,
// the plugin and the MCP server are as TestAWorkersCallLoadsNothingCrewTurnedOff
// recorded them. A synced
// skill and the connectors need a claude.ai account, so no recording has them:
// they're as a call of 2.1.354 on a real one listed them.
func TestEachThingLeftOnFailsTheLoadsCheckUnlessItsKept(t *testing.T) {
	const skills, plugins, servers = `"skills":`, `"plugins":`, `"mcp_servers":`
	for _, tc := range []struct {
		name, list, loads string
		keep, want        string
	}{
		{"a personal skill", skills, `"crew-own",`, "crew-own", "the skill crew-own"},
		{"a synced skill", skills, `"anthropic-skills:crew-synced",`, "crew-synced", "the skill crew-synced"},
		{"a synced skill with the name of a shipped one", skills, `"anthropic-skills:verify",`, "verify", "the skill verify"},
		{"a skill crew didn't find", skills, `"crew-unknown",`, "crew-unknown", "the skill crew-unknown"},
		{"a plugin", plugins, `{"name":"crew-plugin","path":"/p","source":"crew-plugin@crew-market"},`, "crew-plugin@crew-market", "the plugin crew-plugin"},
		{"a skill with the name of a plugin", skills, `"cc-plugin-verbs",`, "cc-plugin-verbs", "the skill cc-plugin-verbs"},
		{"an MCP server", servers, `{"name":"crew-server","status":"pending"}`, "crew-server", "the MCP server crew-server"},
		{"a plugin's server", servers, `{"name":"plugin:crew-plugin:plugin-server","status":"connected"}`, "plugin:crew-plugin:plugin-server", "the MCP server plugin:crew-plugin:plugin-server"},
		{"the connectors", servers, `{"name":"claude.ai Gmail","status":"connected"},{"name":"claude.ai Drive","status":"connected"}`, "connectors", "the claude.ai connectors"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			yours := []string{"crew-own", "crew-synced"}
			cc := loadsCase(yours).copied(t)
			alter(t, filepath.Join(cc.dir, "2.output"), every("system", "init"), replace(tc.list+`\[`, tc.list+"["+tc.loads))
			err := cc.keeps(t, false)
			if want := "the call loaded what should be off: " + tc.want; err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("got %v, want an error ending %q", err, want)
			}
			kept := loadsCase(yours, tc.keep)
			kept.dir = cc.dir
			if err := kept.keeps(t, false); err != nil {
				t.Errorf("kept, it failed the check: %v", err)
			}
		})
	}
}

// A server the settings deny fails the check, though the worker keeps the plugin
// or the connectors it comes with.
func TestADeniedServerFailsTheLoadsCheckWhateverIsKept(t *testing.T) {
	for _, tc := range []struct{ server, keep string }{
		{"crew-server", "crew-server"},
		{"plugin:crew-plugin:plugin-server", "crew-plugin@crew-market"},
		{"claude.ai Gmail", "connectors"},
	} {
		t.Run(tc.server, func(t *testing.T) {
			cc := loadsCase(nil, tc.keep, "not "+tc.server).copied(t)
			init := filepath.Join(cc.dir, "2.output")
			alter(t, init, every("system", "init"), replace(`"plugins":\[`, `"plugins":[{"name":"crew-plugin","path":"/p","source":"crew-plugin@crew-market"},`))
			alter(t, init, every("system", "init"), replace(`"mcp_servers":\[`, `"mcp_servers":[{"name":"`+tc.server+`","status":"connected"},{"name":"claude.ai Drive","status":"connected"}`))
			err := cc.keeps(t, false)
			if want := "the MCP server " + tc.server; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("got %v, want an error naming %s", err, want)
			}
		})
	}
}

// A call doesn't say what command or URL a server has. So when the settings deny
// one by that, a kept server that loads fails the check, and a call that loads
// none passes.
func TestAServerDeniedByCommandOrURLFailsTheLoadsCheckWhenAnyLoads(t *testing.T) {
	cc := loadsCase(nil, "crew-server", "connectors", "not by URL").copied(t)
	if err := cc.keeps(t, false); err != nil {
		t.Errorf("a call that loaded no server failed the check: %v", err)
	}
	alter(t, filepath.Join(cc.dir, "2.output"), every("system", "init"), replace(`"mcp_servers":\[`, `"mcp_servers":[{"name":"crew-server","status":"pending"},{"name":"claude.ai Gmail","status":"connected"}`))
	err := cc.keeps(t, false)
	if want := "Deny it by serverName. The call loaded: crew-server, claude.ai Gmail"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("got %v, want an error ending %q", err, want)
	}
}

// Claude Code ships a skill called verify, which the recorded call loads.
func TestAUsersSkillNeverPassesAsAShippedOne(t *testing.T) {
	err := loadsCase([]string{"verify"}).keeps(t, false)
	if err == nil || !strings.HasSuffix(err.Error(), "should be off: the skill verify") {
		t.Errorf("got %v, want an error naming only the skill verify", err)
	}
}

// A command file at commands/cc-plugin-verbs/private.md is a skill whose name reads
// as one of a plugin Claude Code ships, which the recorded call loads.
func TestAUsersCommandNeverPassesAsAPluginsSkill(t *testing.T) {
	const command = "cc-plugin-verbs:private"
	cc := loadsCase([]string{command}).copied(t)
	alter(t, filepath.Join(cc.dir, "2.output"), every("system", "init"), replace(`"skills":\[`, `"skills":["`+command+`",`))
	err := cc.keeps(t, false)
	if err == nil || !strings.HasSuffix(err.Error(), "should be off: the skill "+command) {
		t.Errorf("got %v, want an error naming only the skill %s", err, command)
	}
	kept := loadsCase([]string{command}, command)
	kept.dir = cc.dir
	if err := kept.keeps(t, false); err != nil {
		t.Errorf("kept, it failed the check: %v", err)
	}
}

// A call that names no list of a kind, in either call, shows nothing of what it
// loaded: only an empty list says it loaded none.
func TestACallThatLeavesOutWhatItLoadedFailsTheLoadsCheck(t *testing.T) {
	for _, call := range []string{"1", "2"} {
		for _, tc := range []struct{ list, kind string }{{"skills", "skills"}, {"plugins", "plugins"}, {"mcp_servers", "MCP servers"}} {
			for how, change := range map[string]func([]byte) []byte{
				"missing": replace(`"`+tc.list+`":`, `"renamed":`),
				"null":    replace(`"`+tc.list+`":\[.*?\]`, `"`+tc.list+`":null`),
			} {
				t.Run(call+"/"+tc.list+"/"+how, func(t *testing.T) {
					cc := loadsCase([]string{"crew-own", "crew-synced"}).copied(t)
					alter(t, filepath.Join(cc.dir, call+".output"), every("system", "init"), change)
					err := cc.keeps(t, false)
					if want := "the call didn't say which " + tc.kind + " it loaded"; err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("got %v, want an error saying %q", err, want)
					}
				})
			}
		}
	}
}

// When Claude Code lists what it loaded in a form crew can't read, both calls do,
// so the entries of the two look alike. They fail the check all the same.
func TestAListCrewCantReadFailsTheLoadsCheck(t *testing.T) {
	for _, tc := range []struct{ name, list, entry, kind string }{
		{"skills as objects", "skills", `{"name":"verify"}`, "skills"},
		{"plugins as IDs", "plugins", `"crew-plugin@crew-market"`, "plugins"},
		{"plugins with no source", "plugins", `{"name":"crew-plugin"}`, "plugins"},
		{"plugins with no name", "plugins", `{"source":"crew-plugin@crew-market"}`, "plugins"},
		{"servers as names", "mcp_servers", `"crew-server"`, "MCP servers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cc := loadsCase([]string{"crew-own", "crew-synced"}).copied(t)
			for _, call := range []string{"1", "2"} {
				alter(t, filepath.Join(cc.dir, call+".output"), every("system", "init"), replace(`"`+tc.list+`":\[.*?\]`, `"`+tc.list+`":[`+tc.entry+`]`))
			}
			err := cc.keeps(t, false)
			if want := "the call didn't say which " + tc.kind + " it loaded"; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("got %v, want an error saying %q", err, want)
			}
		})
	}
}
