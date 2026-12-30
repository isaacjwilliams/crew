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

// bare is the role of a call that loads nothing of the user's (bareOptions), so
// what it loads is what Claude Code ships.
const bare agent.Role = "bare"

// bareOptions are scratchOnly's, for a call that leaves no transcript.
func bareOptions() Options {
	o := scratchOnly()
	o.Unsaved = true
	return o
}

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
	var extra []string
	// By name: what a plugin gives the call is judged with the plugin. Its skill
	// is named plugin:skill, and its server plugin:<plugin>:<server>.
	plugins := map[string]bool{}
	for _, p := range l.Plugins {
		plugins[p.Name] = true
		if !keeps(p.Name) && !keeps(p.Source) && !slices.Contains(shipped.Plugins, p) {
			extra = append(extra, "the plugin "+p.Name)
		}
	}
	for _, loaded := range l.Skills {
		skill, synced := strings.CutPrefix(loaded, syncedPrefix)
		if plugin, _, _ := strings.Cut(skill, ":"); !synced && plugins[plugin] {
			continue
		}
		users := synced || slices.Contains(yours, skill) || !slices.Contains(shipped.Skills, skill)
		if users && !keeps(skill) {
			extra = append(extra, "the skill "+skill)
		}
	}
	connectors := false
	for _, s := range l.Servers {
		plugin, _, _ := strings.Cut(strings.TrimPrefix(s.Name, "plugin:"), ":")
		switch {
		case strings.HasPrefix(s.Name, connectorPrefix):
			connectors = true
		case strings.HasPrefix(s.Name, "plugin:") && plugins[plugin]:
		case !keeps(s.Name):
			extra = append(extra, "the MCP server "+s.Name)
		}
	}
	if connectors && !keeps(ConnectorsKeep) {
		extra = append(extra, "the claude.ai connectors")
	}
	return extra
}
