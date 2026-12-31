package ladoheavy

// LADO fork: how each test runner reads its command line
// (docs/LJY-PRD/TDD.md §5.13). A word narrows a run only when the runner takes
// it as a file or a name filter, so the words its options take are listed here.

import (
	"slices"
	"strings"
)

// runnerRule says how one test runner reads its options.
type runnerRule struct {
	// valued take the next word as their value.
	valued map[string]bool
	// variadic take every word up to the next option.
	variadic map[string]bool
	// narrows pick some tests, or run none.
	narrows []string
}

var runnerInfo = []string{"--help", "-h", "--version", "-v"}

// vitestSwallows are vitest's options with an optional value: they take a
// file that follows them, so `vitest run --coverage a.test.ts` runs the whole
// suite.
var vitestSwallows = setOf(
	"--api", "--bail", "--browser", "--changed", "--coverage", "--inspect", "--inspectBrk",
	"--listTags", "--mergeReports", "--silent", "-u", "--update",
)

var vitestValued = setOf(
	"-r", "--root", "-c", "--config", "-t", "--testNamePattern", "--dir", "--reporter", "--outputFile",
	"--mode", "--pool", "--poolOptions", "--execArgv", "--vmMemoryLimit", "--maxWorkers", "--minWorkers",
	"--environment", "--shard", "--sequence", "--testTimeout", "--hookTimeout", "--teardownTimeout",
	"--retry", "--repeats", "--diff", "--exclude", "--typecheck.checker", "--typecheck.tsconfig",
	"--typecheck.spawnTimeout", "-p", "--project", "--slowTestThreshold", "--maxConcurrency",
	"--fsModuleCachePath", "--expect", "--attachmentsDir", "--configLoader", "--tagsFilter", "--experimental",
)

var jestValued = setOf(
	"-c", "--config", "-w", "--maxWorkers", "-t", "--testNamePattern", "--shard", "--testTimeout",
	"--cacheDirectory", "--changedSince", "--coverageDirectory", "--coverageProvider", "--coverageThreshold",
	"--env", "--testEnvironment", "--testEnvironmentOptions", "--filter", "--globals", "--globalSetup",
	"--globalTeardown", "--maxConcurrency", "--moduleNameMapper", "--openHandlesTimeout", "--outputFile",
	"--preset", "--resolver", "--rootDir", "--runner", "--seed", "--testFailureExitCode",
	"--testResultsProcessor", "--testRunner", "--testSequencer", "--transform", "--workerIdleMemoryLimit",
)

var mochaValued = setOf(
	"-g", "--grep", "-f", "--fgrep", "-t", "--timeout", "-s", "--slow", "-R", "--reporter", "-O",
	"--reporter-option", "--reporter-options", "-r", "--require", "-j", "--jobs", "-u", "--ui", "--retries",
	"--config", "--package", "--extension", "--ignore", "--exclude", "--file", "--spec", "-n", "--node-option",
	"--watch-files", "--watch-ignore",
)

var playwrightValued = setOf(
	"-c", "--config", "-g", "--grep", "--grep-invert", "-j", "--workers", "--browser", "--global-timeout",
	"--max-failures", "--only-changed", "--output", "--repeat-each", "--reporter", "--retries", "--run-agents",
	"--shard", "--test-list", "--test-list-invert", "--timeout", "--trace", "--tsconfig", "--ui-host",
	"--ui-port", "--update-source-method",
)

var bunValued = setOf(
	"-t", "--test-name-pattern", "--timeout", "--rerun-each", "--seed", "--preload", "--reporter",
	"--reporter-outfile", "--coverage-reporter", "--coverage-dir", "--max-concurrency",
)

var runnerRules = map[string]runnerRule{
	"vitest": {valued: union(vitestValued, vitestSwallows), narrows: []string{"-t", "--testNamePattern"}},
	"jest": {
		valued: jestValued,
		variadic: setOf(
			"--collectCoverageFrom", "--coveragePathIgnorePatterns", "--coverageReporters", "--ignoreProjects",
			"--modulePathIgnorePatterns", "--projects", "--reporters", "--roots", "--selectProjects",
			"--setupFiles", "--setupFilesAfterEnv", "--snapshotSerializers", "--testMatch",
			"--testPathIgnorePatterns", "--testRegex", "--transformIgnorePatterns",
		),
		narrows: []string{"-t", "--testNamePattern", "--testPathPattern", "--testPathPatterns", "--listTests"},
	},
	"mocha": {valued: mochaValued, narrows: []string{"-g", "--grep", "-f", "--fgrep"}},
	"playwright": {
		valued:   playwrightValued,
		variadic: setOf("--project"),
		narrows:  []string{"-g", "--grep", "--last-failed", "--list", "--test-list"},
	},
	"bun": {valued: bunValued, narrows: []string{"-t", "--test-name-pattern"}},
}

// anyRunnerValued are the options some runner always gives a value, for a
// package.json script whose runner is unknown.
var anyRunnerValued = union(vitestValued, jestValued, mochaValued, playwrightValued)

func union(sets ...map[string]bool) map[string]bool {
	all := map[string]bool{}
	for _, set := range sets {
		for word := range set {
			all[word] = true
		}
	}
	return all
}

// takesValue reports whether option reads the next word as its value. vitest
// and jest take --max-workers for --maxWorkers, and vitest's
// --coverage.reporter is a part of --coverage.
func takesValue(option string, valued map[string]bool) bool {
	if valued[option] {
		return true
	}
	if !strings.HasPrefix(option, "--") || strings.Contains(option, "=") {
		return false
	}
	option = camelOption(option)
	part, _, _ := strings.Cut(option, ".")
	return valued[option] || valued[part]
}

// camelOption is a --kebab-case option in the --camelCase a rule lists.
func camelOption(option string) string {
	words := strings.Split(strings.TrimPrefix(option, "--"), "-")
	for i, word := range words[1:] {
		if word != "" {
			words[i+1] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return "--" + strings.Join(words, "")
}

// withoutVariadic drops the options of variadic with the words they take.
func withoutVariadic(args []string, variadic map[string]bool) []string {
	var kept []string
	taking := false
	for _, word := range args {
		if strings.HasPrefix(word, "-") {
			taking = variadic[word]
		}
		if !taking {
			kept = append(kept, word)
		}
	}
	return kept
}

// runnerVerdict: a test runner over the whole suite is heavy; files or a name
// filter narrow it. A shard alone does not: shards started side by side are
// the whole suite at once, so each waits for a turn.
func runnerVerdict(runner string, args []string) Verdict {
	rule := runnerRules[runner]
	p := parseArgs(withoutVariadic(args, rule.variadic), rule.valued)
	positional := p.positional
	switch runner {
	case "vitest":
		if len(positional) > 0 {
			switch positional[0] {
			case "run", "watch", "dev":
				positional = positional[1:]
			case "related", "list", "bench", "init":
				return VerdictLight
			}
		}
	case "playwright":
		if len(positional) == 0 || positional[0] != "test" {
			return VerdictLight
		}
		positional = positional[1:]
	}
	return heavyIf(len(positional) == 0 && !p.has(slices.Concat(rule.narrows, runnerInfo)...))
}
