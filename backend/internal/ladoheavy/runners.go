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
	// takes reports whether an option reads the next word as its value.
	takes func(option string) bool
	// variadic reports whether an option takes every word up to the next one.
	variadic func(option string) bool
	// narrows pick some tests, or run none.
	narrows []string
	// dashesDrop is set when the words after a lone "--" pick no files.
	dashesDrop bool
}

var runnerInfo = []string{"--help", "-h", "--version", "-v"}

// vitestSwitches are the options of vitest 3 to 5 that take no value. vitest
// reads the word after any other option as its value, a file too: after
// --update, --outputFile.junit and --pass-with-no-tests as much as after
// --reporter.
var vitestSwitches = setOf(
	"--allowOnly", "--api.allowExec", "--api.allowWrite", "--api.strictPort", "--browser.api.allowExec",
	"--browser.api.allowWrite", "--browser.api.strictPort", "--browser.dependencySourcemaps",
	"--browser.enabled", "--browser.fileParallelism", "--browser.headless", "--browser.importMapMocks",
	"--browser.isolate", "--browser.locators.exact", "--browser.traceView",
	"--browser.traceView.ariaSnapshot", "--browser.traceView.enabled", "--browser.traceView.inlineImages",
	"--browser.traceView.recordCanvas", "--browser.trackUnhandledErrors", "--browser.ui", "--cache",
	"--clearCache", "--clearScreen", "--color", "--coverage", "--coverage.all", "--coverage.allowExternal",
	"--coverage.autoAttachSubprocess", "--coverage.clean", "--coverage.cleanOnRerun", "--coverage.enabled",
	"--coverage.excludeAfterRemap", "--coverage.reportOnFailure", "--coverage.skipFull",
	"--coverage.thresholds.100", "--dangerouslyIgnoreUnhandledErrors", "--detectAsyncLeaks", "--diff.expand",
	"--diff.includeChangeCounts", "--diff.omitAnnotationLines", "--diff.printBasicPrototype",
	"--disableConsoleIntercept", "--dom", "--expandSnapshotDiff", "--expect.requireAssertions",
	"--experimental.diagnostics", "--experimental.diagnostics.environment",
	"--experimental.diagnostics.import", "--experimental.diagnostics.isolate",
	"--experimental.diagnostics.transform", "--experimental.fsModuleCache", "--experimental.importDurations",
	"--experimental.importDurations.failOnDanger", "--experimental.importDurations.thresholds",
	"--experimental.nodeLoader", "--experimental.preParse", "--experimental.recordDependencies",
	"--experimental.traceTimeline", "--experimental.viteModuleRunner", "--fileParallelism", "--fsModuleCache",
	"--globals", "--help", "--hideSkippedTests", "--includeTaskLocation", "--injectCjsGlobals", "--isolate",
	"--lastFailed", "--logHeapUsage", "--open", "--passWithNoTests", "--poolOptions.forks.isolate",
	"--poolOptions.forks.singleFork", "--poolOptions.threads.isolate", "--poolOptions.threads.singleThread",
	"--poolOptions.threads.useAtomics", "--poolOptions.vmForks.isolate", "--poolOptions.vmForks.singleFork",
	"--poolOptions.vmThreads.isolate", "--poolOptions.vmThreads.singleThread",
	"--poolOptions.vmThreads.useAtomics", "--printConsoleTrace", "--run", "--sequence.concurrent",
	"--sequence.shuffle", "--sequence.shuffle.files", "--sequence.shuffle.tests", "--sharedViteServer",
	"--sinceLastRun", "--standalone", "--strictTags", "--typecheck", "--typecheck.allowJs",
	"--typecheck.build", "--typecheck.enabled", "--typecheck.ignoreSourceErrors", "--typecheck.only", "--ui",
	"--version", "--watch", "-h", "-v", "-w",
)

func vitestTakes(option string) bool {
	return !vitestSwitches[option] && !strings.HasPrefix(option, "--no-")
}

// vitestValued are the options anyRunnerTakes knows of vitest.
var vitestValued = setOf(
	"-r", "--root", "-c", "--config", "-t", "--testNamePattern", "--dir", "--reporter", "--outputFile",
	"--mode", "--pool", "--poolOptions", "--execArgv", "--vmMemoryLimit", "--maxWorkers", "--minWorkers",
	"--environment", "--shard", "--sequence", "--testTimeout", "--hookTimeout", "--teardownTimeout",
	"--retry", "--repeats", "--diff", "--exclude", "-p", "--project", "--slowTestThreshold",
	"--maxConcurrency", "--fsModuleCachePath", "--expect", "--attachmentsDir", "--configLoader",
	"--tagsFilter", "--experimental", "--api", "--bail", "--changed", "--inspect", "--inspectBrk",
	"--listTags", "--mergeReports", "--silent", "--update", "--workspace",
)

var jestValued = setOf(
	"-c", "--config", "-w", "--maxWorkers", "-t", "--testNamePattern", "--shard", "--testTimeout",
	"--cacheDirectory", "--changedSince", "--collectCoverageFrom", "--coverageDirectory", "--coverageProvider",
	"--coverageThreshold", "--env", "--testEnvironment", "--testEnvironmentOptions", "--filter", "--globals",
	"--globalSetup", "--globalTeardown", "--maxConcurrency", "--moduleNameMapper", "--openHandlesTimeout", "--outputFile",
	"--preset", "--resolver", "--rootDir", "--runner", "--seed", "--testFailureExitCode",
	"--testResultsProcessor", "--testRunner", "--testSequencer", "--transform", "--haste", "--notifyMode",
	"--prettierPath", "--workerGracefulExitTimeout",
)

var mochaValued = setOf(
	"-g", "--grep", "-f", "--fgrep", "-t", "--timeout", "-s", "--slow", "-R", "--reporter", "-O",
	"--reporter-option", "--reporter-options", "-r", "--require", "-j", "--jobs", "-u", "--ui", "--retries",
	"--config", "--package", "--extension", "--ignore", "--exclude", "--file", "--spec", "-n",
	"--node-option", "--watch-files", "--watch-ignore", "--global", "--globals", "--timeouts",
)

var playwrightValued = setOf(
	"-c", "--config", "-g", "--grep", "--grep-invert", "-j", "--workers", "--browser", "--global-timeout",
	"--max-failures", "--only-changed", "--output", "--repeat-each", "--reporter", "--retries",
	"--run-agents", "--shard", "--test-list", "--test-list-invert", "--timeout", "--trace", "--tsconfig",
	"--ui-host", "--ui-port", "--update-source-method",
)

// playwrightSwallows take the next word as an optional value.
var playwrightSwallows = setOf(
	"--debug", "-u", "--update-snapshots",
)

var bunValued = setOf(
	"-t", "--test-name-pattern", "--timeout", "--rerun-each", "--seed", "--preload", "--reporter",
	"--reporter-outfile", "--coverage-reporter", "--coverage-dir", "--max-concurrency", "--retry", "--shard",
	"--timings", "--parallel-delay", "--path-ignore-patterns", "-r", "--require", "--import", "--env-file",
	"--cwd", "-d", "--define", "-l", "--loader", "--conditions", "--tsconfig-override",
)

var runnerRules = map[string]runnerRule{
	"vitest": {takes: vitestTakes, narrows: []string{"-t", "--testNamePattern"}, dashesDrop: true},
	"jest": {
		takes: listed(jestValued),
		variadic: evenInline(listed(setOf(
			"--coveragePathIgnorePatterns", "--coverageReporters", "--ignoreProjects",
			"--moduleDirectories", "--moduleFileExtensions", "--modulePathIgnorePatterns", "--modulePaths",
			"--projects", "--reporters", "--roots", "--selectProjects", "--setupFiles", "--setupFilesAfterEnv",
			"--snapshotSerializers", "--testMatch", "--testPathIgnorePatterns", "--testRegex",
			"--transformIgnorePatterns", "--unmockedModulePathPatterns", "--watchPathIgnorePatterns",
		))),
		narrows: []string{"-t", "--testNamePattern", "--testPathPattern", "--testPathPatterns", "--listTests"},
	},
	"mocha": {takes: listed(mochaValued), narrows: []string{"-g", "--grep", "-f", "--fgrep", "--spec"}},
	"playwright": {
		takes:    listed(union(playwrightValued, playwrightSwallows)),
		variadic: listed(setOf("--project")),
		narrows:  []string{"-g", "--grep", "--last-failed", "--list", "--test-list"},
	},
	"bun": {takes: listed(bunValued), narrows: []string{"-t", "--test-name-pattern"}},
}

// anyRunnerValued are the options some runner always gives a value.
var anyRunnerValued = union(vitestValued, jestValued, mochaValued, playwrightValued)

// anyRunnerTakes reads an option of a package.json script whose runner is
// unknown.
func anyRunnerTakes(option string) bool {
	return listed(anyRunnerValued)(option) || strings.HasPrefix(option, "--") && vitestTakes(option) &&
		(strings.Contains(option, ".") || vitestSwitches[camelOption(option)])
}

// anyRunnerVariadic is anyRunnerTakes for the options that take every word up
// to the next one.
func anyRunnerVariadic(option string) bool {
	return runnerRules["jest"].variadic(option) || runnerRules["playwright"].variadic(option)
}

func union(sets ...map[string]bool) map[string]bool {
	all := map[string]bool{}
	for _, set := range sets {
		for word := range set {
			all[word] = true
		}
	}
	return all
}

// listed is the rule of a tool whose options that take a value are valued.
// jest takes --max-workers for --maxWorkers.
func listed(valued map[string]bool) func(option string) bool {
	return func(option string) bool {
		return valued[option] || strings.HasPrefix(option, "--") && valued[camelOption(option)]
	}
}

// evenInline is rule for an option with "=value" too: jest reads the words
// after --projects=web as more projects.
func evenInline(rule func(option string) bool) func(option string) bool {
	return func(option string) bool {
		name, _, _ := strings.Cut(option, "=")
		return rule(name)
	}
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
func withoutVariadic(args []string, variadic func(option string) bool) []string {
	if variadic == nil {
		return args
	}
	var kept []string
	taking := false
	for _, word := range args {
		if strings.HasPrefix(word, "-") {
			taking = variadic(word)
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
	p := readOptions(withoutVariadic(args, rule.variadic), rule.takes)
	if !rule.dashesDrop {
		p = p.pastDashes(rule.takes)
	}
	positional := p.positional
	switch runner {
	case "vitest":
		if len(positional) > 0 {
			switch positional[0] {
			case "run", "watch", "dev", "bench":
				positional = positional[1:]
			case "related", "list", "init":
				return VerdictLight
			}
		}
	case "playwright":
		if len(positional) == 0 {
			return VerdictUnknown
		}
		if positional[0] != "test" {
			return VerdictLight
		}
		positional = positional[1:]
	}
	return heavyIf(len(positional) == 0 && !p.has(slices.Concat(rule.narrows, runnerInfo)...))
}
