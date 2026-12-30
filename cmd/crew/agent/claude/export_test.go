package claude

// ExitStatus lets this package's external tests, which replay recordings,
// report a call's exit status as its own tests do.
type ExitStatus = exitStatus

// LongestInstructions lets a broken recording cut the instructions short.
const LongestInstructions = longestInstructions

// ScratchOnly and Flags let a recorded case keep this machine's Claude Code
// setup out of its calls as a check does.
func ScratchOnly(commands ...string) Options { return scratchOnly(commands...) }

func (o Options) Flags() []string { return o.flags() }
