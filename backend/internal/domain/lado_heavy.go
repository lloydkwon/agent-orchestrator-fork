package domain

// LADO fork: the marks of the heavy-run turn (docs/LJY-PRD/TDD.md §5.13; issue
// #257 in the LJY981008 fork, #118 here). Heavy builds and tests of LADO's
// execution workers run one turn at a time across the whole computer, up to a
// count the dispatch setting MaxHeavyRuns gives, through
// `ao lado heavy -- <command>` (backend/internal/ladoheavy). The turn lives in
// OS file locks under <data dir>/lado/heavy, not in the daemon, so a holder
// that dies frees it and a daemon restart keeps it.

const (
	// LadoHeavyEnv marks a session whose heavy commands must take a turn. The
	// session manager puts it on an execution worker's launch environment; its
	// value is the approved plan's test_commands as a JSON array of strings,
	// which the command hook compares with what the worker runs.
	LadoHeavyEnv = "AO_LADO_HEAVY"
	// LadoHeavyTurnEnv is set to LadoHeavyTurnOn on the command a turn runs,
	// so a heavy command nested inside it does not wait for a second turn.
	LadoHeavyTurnEnv = "AO_LADO_HEAVY_TURN"
	// LadoHeavyTurnOn is LadoHeavyTurnEnv's only value.
	LadoHeavyTurnOn = "1"
	// LadoHeavyEnvMaxBytes caps LadoHeavyEnv's value. The side that sets the
	// mark puts "[]" there instead of a longer array and logs a warning, so a
	// plan with huge test_commands cannot bloat every worker's environment.
	LadoHeavyEnvMaxBytes = 16 << 10
)
