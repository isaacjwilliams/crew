package main

// These commands are for crew-e2e.sh alone: it builds this file into a crew of
// its own, so no crew under test has them.
//
// start-worker puts a task in flight in a worktree the suite made: it starts a
// fresh worker there, as crew starts any, and records the worktree, its base, the
// worker and the status, as crew dispatch does. The prompt and the Log line are
// its own.
//
// resume-worker resumes a task's --bg worker on its latest round or a note
// (Crew.followup), which no command of crew's does any more.
//
// crew start-worker TASK WORKTREE BASE_SHA
// crew resume-worker TASK [--fresh] [--note TEXT]
func init() {
	addCommand("start-worker", func(c *Crew, args []string) error {
		t, err := c.resolveTask(args[0])
		if err != nil {
			return err
		}
		p, err := c.loadProject(t.Project())
		if err != nil {
			return err
		}
		start, err := c.launchWorker(p, t.Model(), t.Effort())
		if err != nil {
			return err
		}
		if err := c.lock(); err != nil {
			return err
		}
		t.Set("worktree", args[1])
		t.Set("base_sha", args[2])
		t.Set("worker_name", "crew-"+p.Name+"-"+t.ID())
		l, err := c.launchSession(start, t.Doc, args[1], "You are the implementer for task "+t.ID()+" in project "+p.Name+".", false)
		if err != nil {
			return err
		}
		l.record(t.Doc)
		// The suite's last checks hold every status record to the commands that make them.
		if err := t.SetStatus(Working, "crew dispatch"); err != nil {
			return err
		}
		t.Log("in flight: worker " + l.job + " in " + args[1])
		c.commit("in flight " + p.Name + "/" + t.ID())
		return nil
	})
	addCommand("resume-worker", func(c *Crew, args []string) error {
		const use = "crew resume-worker TASK [--fresh] [--note TEXT]"
		var with followupWith
		words, err := parseArgs(args, map[string]*string{"--note": &with.note}, map[string]*bool{"--fresh": &with.fresh}, use)
		if err != nil {
			return err
		}
		t, err := c.resolveTask(words[0])
		if err != nil {
			return err
		}
		_, err = c.followup(t, "crew followup", with)
		return err
	})
}
