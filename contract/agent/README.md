# Agent

The agent connection is the one way crew starts an agent call, steers it, follows what it does and reads back what it returned. Crew starts each call with a group: the directory the call works in, and the means to end every process it starts. Nothing in it names an agent. Each agent crew can run is an implementation of its own, and every one keeps these obligations.

Each obligation has a check that runs against any implementation, in a scratch directory, with prompts any agent can follow, and that fails against an agent that breaks the obligation. A promise belongs in this contract only when a check can make it happen against any agent, with at most the implementation's help in setting up what the check needs, such as letting its commands run, giving a role the instructions a check chooses, or naming a model it has. What crew relies on beyond that belongs in that agent's own checks.

`crew doctor --with-agents` runs every check, and the agent's own, against the agent installed on the machine, with real calls on its light model, and prints a line for each. `crew tick` runs them too, after the agent or crew changes version, or a project is added.

## Obligations

- **A1** A call returns a result that meets its schema, in the session crew chose for it, with the usage and cost of the whole session so far, kept apart by model: a later turn's are the totals of every turn, for each model.
- **A2** A call that can't meet its schema ends its turn saying it has no result that meets the schema, and returns no result.
- **A3** A call that resumes a session carries it on, in the same session, and its usage counts the earlier calls', for each model.
- **A4** A call's events show each turn starting before the agent says or does anything in it, its text, its tool calls and their ends, a subagent's text under the tool call that started it, and background work starting and ending, each piece by an ID.
- **A5** A message sent into a call is given an ID, and shows under that ID as queued, then as taken in: one sent while a tool runs before the turn ends, and one sent after the turn has ended before it starts a new turn.
- **A6** An interrupt ends the turn, and what it was running, and the turn says it was interrupted. A call resuming the session carries on from what the interrupted turn did.
- **A7** A call whose input closes mid-turn ends that turn before it exits: with its result, or saying it was interrupted.
- **A8** A call whose input has closed exits only once its background work has ended. Work that ends between turns starts a turn, which tells the agent so, if only one with nothing to do.
- **A9** Ending a call's group leaves nothing it started running: a background command, a command in a session of its own, or one that left the directory. The call then exits with an error; a call that exits of its own accord exits with none.
- **A10** Reading a running call's output a piece at a time, each read starting where the last ended, gives the same events as one read of the whole output after the call exits: none twice, none half-read.
- **A11** A call's events can be read as it runs, before its turn ends.
- **A12** A reader that didn't start a call reads the same events from its output as the one that did.
- **A13** A call that resumes a session the agent can't resume ends its only turn saying the session can't be resumed, and does nothing else.
- **A14** In a call with no schema, a turn that ends of its own accord ends with no error and no result, and returns the agent's answer as text.
- **A15** A call's events also hold what's said about the call besides its agent's own output, each as a diagnostic: a warning beside its answer, say, or why the agent, or what starts it, couldn't run. A new session under an ID already in use is one: the agent refuses it once its call has started, and the call's events say why.
- **A16** A call works in its group's directory: what it runs, runs there.
- **A17** A call runs on after the process that started it has gone, whether that process exits of its own accord or is ended by a TERM sent to it alone, not to its process group. Its input closes then, so its turn ends as A7 has it, as a reader that didn't start the call reads it. The implementation's help here is a command for a process of the check's own, which starts the call and then goes.
- **A18** A role's fingerprint, taken when a session of the role starts and again later, changes whenever a fresh call of the role would now start with other instructions or settings from crew than the session started with: the role's own, or those of the subagents it may run. It stays the same while those are unchanged, whatever the call's working directory or the user's own setup holds, and whatever each call asks for itself, such as its model, its effort and its prompt.
- **A19** A call may read files in each extra directory it's given besides the one it works in, and write files there.
- **A20** A call runs on the model it asks for, and its usage shows that model's spend.
- **A21** A failure the agent reports comes back as a failure, in the agent's own words, and never as an answer or a turn that couldn't meet its schema. A call that asks for a model the agent doesn't have is one: the turn ends failed, or the agent refuses the call before its turn starts, with a diagnostic and an error exit. Either way its reason names the model.
- **A22** Background work that ends during a turn is told to the agent in that turn, or in a turn that starts after it.
- **A23** A call whose group is ended after a turn, while its background work runs, starts no turn.

The code these obligations speak for is listed below.

```covers
cmd/crew/agent.Agent
cmd/crew/agent.Call
cmd/crew/agent.Contract
cmd/crew/agent/agenttest.Fake
```
