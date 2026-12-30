package claude

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// ConnectorsKeep is the name that keeps the claude.ai connectors, in a
// project's KEEP_LOADED and here.
const ConnectorsKeep = "claude.ai"

const (
	syncedPrefix    = "anthropic-skills:"
	connectorPrefix = "claude.ai "
)

// LoadsOnlyWhatsKept checks that a call with options loads nothing of the
// user's own but what keeps says it may, by the name of a skill, plugin or
// server, a plugin's id, or ConnectorsKeep. What Claude Code ships passes too.
// A skill that has the name of one of the user's skills, which yours lists,
// counts as the user's, whether or not Claude Code ships one of that name. The
// caller names the check, which it may run for several projects.
func LoadsOnlyWhatsKept(options Options, yours []string, keeps func(name string) bool) Check {
	return Check{Options: options, Check: agent.Check{Run: func(ctx context.Context, impl agent.Implementation, dir string) error {
		shipped, err := loadedBy(ctx, impl.New(), dir, bare)
		if err != nil {
			return err
		}
		loaded, err := loadedBy(ctx, impl.New(), dir, "")
		if err != nil {
			return err
		}
		if extra := loaded.notKept(shipped, yours, keeps); len(extra) > 0 {
			return fmt.Errorf("the call loaded what should be off: %s", strings.Join(extra, ", "))
		}
		return nil
	}}}
}

// loadedBy is the init line of a call in role, which names what it loaded.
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
	return lines[i], nil
}

// notKept says what l, an init line, names of the user's that keeps doesn't,
// shipped being the init line of a call that loaded nothing of the user's.
func (l Line) notKept(shipped Line, yours []string, keeps func(name string) bool) []string {
	return slices.Concat(l.pluginsNotKept(shipped, keeps), l.skillsNotKept(shipped, yours, keeps), l.serversNotKept(keeps))
}

// pluginsNotKept are the plugins, but for those Claude Code ships, that keeps
// names neither by name nor by id.
func (l Line) pluginsNotKept(shipped Line, keeps func(name string) bool) []string {
	var extra []string
	for _, p := range l.Plugins {
		if !slices.Contains(shipped.Plugins, p) && !keeps(p.Name) && !keeps(p.Source) {
			extra = append(extra, "the plugin "+p.Name)
		}
	}
	return extra
}

// skillsNotKept are the user's skills that keeps doesn't name. A plugin's skill,
// plugin:skill, is judged with its plugin.
func (l Line) skillsNotKept(shipped Line, yours []string, keeps func(name string) bool) []string {
	var extra []string
	for _, loaded := range l.Skills {
		skill, synced := strings.CutPrefix(loaded, syncedPrefix)
		plugin, _, namesPlugin := strings.Cut(skill, ":")
		if !synced && namesPlugin && l.hasPlugin(plugin) {
			continue
		}
		isUsers := synced || slices.Contains(yours, skill) || !slices.Contains(shipped.Skills, skill)
		if isUsers && !keeps(skill) {
			extra = append(extra, "the skill "+skill)
		}
	}
	return extra
}

// serversNotKept are the MCP servers that keeps doesn't name, with the claude.ai
// connectors as one. A plugin's server, plugin:<plugin>:<server>, is judged with
// its plugin.
func (l Line) serversNotKept(keeps func(name string) bool) []string {
	var extra []string
	connectors := false
	for _, s := range l.Servers {
		rest, fromPlugin := strings.CutPrefix(s.Name, "plugin:")
		plugin, _, _ := strings.Cut(rest, ":")
		switch {
		case strings.HasPrefix(s.Name, connectorPrefix):
			connectors = true
		case fromPlugin && l.hasPlugin(plugin):
		case !keeps(s.Name):
			extra = append(extra, "the MCP server "+s.Name)
		}
	}
	if connectors && !keeps(ConnectorsKeep) {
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
