package claude

// ExitStatus lets this package's external tests, which replay recordings,
// report a call's exit status as its own tests do.
type ExitStatus = exitStatus

// LongestInstructions lets a broken recording cut the instructions short.
const LongestInstructions = longestInstructions

// Flags lets a recorded case add options to a command line crew made.
func (o Options) Flags() []string { return o.flags() }
