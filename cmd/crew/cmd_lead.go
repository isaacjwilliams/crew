package main

// Starting the lead: crew lead, which bin/lead runs. A lead runs in the home's lead/, whose settings
// make the session the lead and give it the ledger and the project checkouts.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

func init() {
	addCommand("lead", cmdLead)
	addHelp(helpEntry{
		section: helpSetup,
		order:   100,
		usage:   `crew lead [--project P] [claude options] ["<request>"]`,
		text: `Talk to the lead, in a new session (lead -c
continues the last one); bin/lead runs it`,
	})
	addHelp(helpEntry{
		section: helpSetup,
		order:   110,
		usage:   `crew lead --hook`,
		text: `From the lead's SessionStart and UserPromptSubmit
hooks: tell the session what crew did since its
previous prompt, and when the lead's instructions
or settings changed since it started. After a
compaction, tell it to load its procedures again
(always exits 0)`,
	})
}

// leadNamePrefix starts the name of a lead for one project, "lead-<project>".
// crew costs reads it back from the transcript to tell whose spend a lead's is.
const leadNamePrefix = "lead-"

// crew lead [--project P] [claude options] ["<request>"]: talk to the lead. Every
// run starts a new session; the ledger, not the conversation, carries state
// between them. `lead -c` continues the most recent lead conversation, and
// `lead "<request>"` starts on the request.
//
// A lead works on one project when --project names it, or when it's started in
// that project's repo; crew's commands then default to that project. Otherwise
// it works on every project. CREW_PROJECT carries the choice to the session, and
// CREW_LEAD_FINGERPRINT and CREW_LEAD_INSTRUCTIONS what it loads, for crew lead
// --hook.
//
// The lead runs on the user's machine, not as a cloud session. A cloud session
// can't load the user's agents or plugins, runs on a throwaway machine and can't
// start background sessions.
func cmdLead(c *Crew, args []string) error {
	if len(args) > 0 && args[0] == "--hook" {
		return c.leadHook(os.Stdin)
	}
	project, claudeArgs, err := takeProject(args)
	if err != nil {
		return err
	}
	proj, err := c.scope(project, false)
	if err != nil {
		return err
	}
	// Every lead loads lead/.mcp.json, so bring it up to date first: a project
	// lead's --settings switch off the other projects' servers as it lists them.
	// A project's problem is reported and doesn't stop the lead.
	c.syncMCP()
	name, sessionProject := "lead", allProjects
	if proj != "" {
		name, sessionProject = leadNamePrefix+proj, proj
	}
	flags, fingerprint, err := c.leadLaunch(proj)
	if err != nil {
		return err
	}
	cmd := c.claude(slices.Concat([]string{"--name", name}, flags, claudeArgs)...)
	cmd.Env = append(cmd.Env, "CREW_PROJECT="+sessionProject, "CREW_LEAD_FINGERPRINT="+fingerprint, "CREW_LEAD_INSTRUCTIONS="+c.leadInstructions())
	// The session loads lead/.mcp.json and the lead's settings from lead/, and
	// any skills in the home's .claude/, as its project's. Workers and goal leads
	// get those through --add-dir.
	if err := os.Chdir(c.path("lead")); err != nil {
		return fail("%s is missing", c.path("lead"))
	}
	return c.tools.execClaude(cmd)
}

// leadLaunch is the flags a lead for proj ("" for every project) starts with,
// besides its name, and the fingerprint of what it loads. The flags are its
// permission mode, and --settings that turn off the other projects' servers
// (leadMCPSettings) and what a lead doesn't use of yours (leanSettings). A lead
// keeps what its projects' KEEP_LOADED name, and what shares a name with the
// home's skills and lead/.mcp.json's servers (theirs); it works in no repo, so it has
// no repo's to keep as a worker does. The fingerprint counts the lead's settings
// file and its agent files too.
func (c *Crew) leadLaunch(proj string) (flags []string, fingerprint string, err error) {
	settings, flagSettings := c.Settings, newObject()
	keep := keepList{theirs: c.theirs(serversIn(c.path(leadMCPFile)), "")}
	for _, p := range c.projects(proj) {
		s, err := c.projectSettings(p)
		if err != nil {
			// A lead for every project starts without one whose settings are
			// broken, as syncMCP does, which reports them.
			if p != proj {
				continue
			}
			return nil, "", err
		}
		keep.named = append(keep.named, strings.Fields(s["KEEP_LOADED"])...)
		// A lead for one project takes its permission mode from that project.
		if p == proj {
			settings = s
		}
	}
	if proj != "" {
		if flagSettings, err = c.leadMCPSettings(proj); err != nil {
			return nil, "", err
		}
	}
	lean := newLaunchSettings(flagSettings, "lead", keep, func(s *object) string { return encodeJSON(s, false) })
	files := append([]string{c.path("lead/.claude/settings.json")}, c.agentFiles("lead")...)
	flags, fingerprint = lean.flagsAndFingerprint([]string{"--permission-mode", settings["LEAD_PERMISSION_MODE"]}, files)
	return flags, fingerprint, nil
}

// leadInstructions is the fingerprint of a lead's instructions alone, without the
// settings and flags leadLaunch's counts too.
func (c *Crew) leadInstructions() string {
	return claudecode.Fingerprint(nil, c.agentFiles("lead")...)
}

// loadAgain is what a lead's or goal lead's session hears once it's compacted.
const loadAgain = "crew: this conversation was compacted, which took away the text of every procedure you had loaded, though the summary may describe one. Before your next step on work that has a procedure, load it again with `crew procedure`, every name in its row.\n"

// crew lead --hook, the lead's SessionStart and UserPromptSubmit hook: Claude
// Code adds what it prints to the prompt. With each prompt, the session hears
// the news since its previous one (leadNews). A lead runs on the instructions
// and settings it started with, so once they've changed, crew lead's session
// is also told to have the user start a new lead. A session that starts while no
// project is registered is told that, so the lead can offer to add the first
// one without running a command to find out. A compaction takes the text of the
// procedures a session loaded, so it's told to load them again. That's all a
// goal lead hears, which runs with the lead's settings (see inWorkerOrGoalLead).
func (c *Crew) leadHook(in io.Reader) error {
	// Claude Code keeps session_id across -c and --resume.
	var input struct {
		SessionID string `json:"session_id"`
		Event     string `json:"hook_event_name"`
		Source    string `json:"source"` // what started the session, at SessionStart
	}
	// Without a session ID in the input, leadNews has no record to keep and says nothing.
	json.NewDecoder(in).Decode(&input)
	if input.Source == "compact" {
		fmt.Print(loadAgain)
	}
	if inWorkerOrGoalLead() {
		return nil
	}
	// The project crew lead gave the session in CREW_PROJECT.
	proj, err := c.scope("", false)
	if err != nil {
		return err
	}
	// A session that's starting has just loaded what's current: nothing has changed.
	starting := input.Event == "SessionStart"
	var out string
	if starting && len(c.projects("")) == 0 {
		out = "crew: no project is registered, so this is a new crew.\n"
	}
	if started := os.Getenv("CREW_LEAD_FINGERPRINT"); started != "" && !starting {
		_, current, err := c.leadLaunch(proj)
		if err != nil {
			return err
		}
		// A conversation lead -c continued is in a new process, which read the settings
		// afresh, but it still runs on the instructions in its record.
		s, recorded := c.readSessionNews(input.SessionID)
		if started != current || recorded && s.instructions != c.leadInstructions() {
			out = fmt.Sprintf("crew's lead instructions or settings changed since this session started (crew is now %s). Tell the user once, briefly, that they should quit and start a new lead to get them.\n", c.crewVersion())
		}
	}
	loaded := os.Getenv("CREW_LEAD_INSTRUCTIONS") // what this process gives a conversation that starts, or is compacted
	switch input.Source {
	case "compact":
		c.tookUpInstructions(input.SessionID, loaded)
	case "resume", "fork":
		loaded = "" // it runs on those its conversation began with, which only a record says
	}
	out += c.leadNews(input.SessionID, proj, loaded, starting, claudecode.HookOutputCap-utf8.RuneCountInString(out))
	fmt.Print(out)
	return nil
}
