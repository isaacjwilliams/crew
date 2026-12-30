package claude

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

const (
	syncedPrefix    = "anthropic-skills:"
	connectorPrefix = "claude.ai "
)

// Kept is what a call may load of the user's own. Each kind is asked for by
// itself, since a plugin, a skill and a server can share a name.
type Kept interface {
	KeepsPlugin(id string) bool // id is name@marketplace
	KeepsSkill(name string) bool
	KeepsServer(name string) bool
	KeepsConnectors() bool // the claude.ai connectors, all together
	// DeniedServers are the names of the servers the call's settings deny: the
	// user's own, a plugin's or a connector. A denied one isn't kept, even when
	// its plugin or the connectors are. unnamed is whether the settings also deny
	// servers by something else than their name.
	DeniedServers() (names []string, unnamed bool)
}

// LoadsOnlyWhatsKept checks that a call with options loads nothing of the
// user's own but what's kept. What Claude Code ships passes too. A skill that
// has the name of one of the user's skills, which yours lists, counts as the
// user's, whether or not Claude Code ships one of that name. A call names its
// servers but not their commands or URLs, so when one is denied by those, the
// check can't pass a call that loads any server. The caller names the check,
// which it may run for several projects.
func LoadsOnlyWhatsKept(options Options, yours []string, kept Kept) Check {
	return Check{Options: options, Check: agent.Check{Run: func(ctx context.Context, impl agent.Implementation, dir string) error {
		shipped, err := loadedBy(ctx, impl.New(), dir, bare)
		if err != nil {
			return err
		}
		loaded, err := loadedBy(ctx, impl.New(), dir, "")
		if err != nil {
			return err
		}
		if extra := loaded.notKept(shipped, yours, kept); len(extra) > 0 {
			return fmt.Errorf("the call loaded what should be off: %s", strings.Join(extra, ", "))
		}
		if _, unnamed := kept.DeniedServers(); unnamed && len(loaded.Servers) > 0 {
			var servers []string
			for _, s := range loaded.Servers {
				servers = append(servers, s.Name)
			}
			// The servers come last: doctor cuts off a long message's end.
			return fmt.Errorf("the settings deny an MCP server by command or URL, and nothing shows whether it's one the call loaded. Deny it by serverName. The call loaded: %s", strings.Join(servers, ", "))
		}
		return nil
	}}}
}

// loadedBy is the init line of a call in role, which names what it loaded. Claude
// Code writes an empty list when it loaded none of a kind, so a list that's
// missing shows nothing. Nor does one with an entry crew can't read, which
// decodes to an empty name.
func loadedBy(ctx context.Context, a agent.Agent, dir string, role agent.Role) (Line, error) {
	output, err := agent.Began(ctx, a, dir, role)
	if err != nil {
		return Line{}, err
	}
	lines, _, err := ReadLines(output, 0)
	if err != nil {
		return Line{}, err
	}
	i := slices.IndexFunc(lines, func(l Line) bool { return l.Subtype == "init" })
	if i < 0 {
		return Line{}, errors.New("the call didn't say what it loaded")
	}
	loaded := lines[i]
	for _, list := range []struct {
		kind       string
		missing    bool
		unreadable bool
	}{
		{"skills", loaded.Skills == nil, slices.Contains(loaded.Skills, "")},
		{"plugins", loaded.Plugins == nil, slices.ContainsFunc(loaded.Plugins, func(p loadedPlugin) bool { return p.Name == "" || p.Source == "" })},
		{"MCP servers", loaded.Servers == nil, slices.Contains(loaded.Servers, loadedServer{})},
	} {
		if list.missing || list.unreadable {
			return Line{}, fmt.Errorf("the call didn't say which %s it loaded in a way crew can read, so nothing shows what's off", list.kind)
		}
	}
	return loaded, nil
}

// notKept says what l, an init line, names of the user's that isn't kept,
// shipped being the init line of a call that loaded nothing of the user's.
func (l Line) notKept(shipped Line, yours []string, kept Kept) []string {
	return slices.Concat(l.pluginsNotKept(shipped, kept), l.skillsNotKept(shipped, yours, kept), l.serversNotKept(kept))
}

// pluginsNotKept are the plugins, but for those Claude Code ships, that aren't
// kept.
func (l Line) pluginsNotKept(shipped Line, kept Kept) []string {
	var extra []string
	for _, p := range l.Plugins {
		if !slices.Contains(shipped.Plugins, p) && !kept.KeepsPlugin(p.Source) {
			extra = append(extra, "the plugin "+p.Name)
		}
	}
	return extra
}

// skillsNotKept are the user's skills that aren't kept. A plugin's skill,
// plugin:skill, is judged with its plugin, but one of the user's command files
// can have such a name too: commands/a/b.md is a:b.
func (l Line) skillsNotKept(shipped Line, yours []string, kept Kept) []string {
	var extra []string
	for _, loaded := range l.Skills {
		skill, synced := strings.CutPrefix(loaded, syncedPrefix)
		plugin, _, namesPlugin := strings.Cut(skill, ":")
		isPlugins := namesPlugin && l.hasPlugin(plugin)
		isUsers := synced || slices.Contains(yours, skill) || !isPlugins && !slices.Contains(shipped.Skills, skill)
		if isUsers && !kept.KeepsSkill(skill) {
			extra = append(extra, "the skill "+skill)
		}
	}
	return extra
}

// serversNotKept are the MCP servers that aren't kept, with the claude.ai
// connectors as one. A plugin's server, plugin:<plugin>:<server>, is judged with
// its plugin. One that's denied is named by itself.
func (l Line) serversNotKept(kept Kept) []string {
	var extra []string
	denied, _ := kept.DeniedServers()
	connectors := false
	for _, s := range l.Servers {
		rest, fromPlugin := strings.CutPrefix(s.Name, "plugin:")
		plugin, _, _ := strings.Cut(rest, ":")
		switch {
		case slices.Contains(denied, s.Name):
			extra = append(extra, "the MCP server "+s.Name)
		case strings.HasPrefix(s.Name, connectorPrefix):
			connectors = true
		case fromPlugin && l.hasPlugin(plugin):
		case !kept.KeepsServer(s.Name):
			extra = append(extra, "the MCP server "+s.Name)
		}
	}
	if connectors && !kept.KeepsConnectors() {
		extra = append(extra, "the claude.ai connectors")
	}
	return extra
}

// hasPlugin is whether l names a plugin called name.
func (l Line) hasPlugin(name string) bool {
	for _, p := range l.Plugins {
		if p.Name == name {
			return true
		}
	}
	return false
}
