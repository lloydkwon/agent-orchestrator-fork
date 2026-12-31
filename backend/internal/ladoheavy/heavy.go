package ladoheavy

import (
	"path/filepath"
	"slices"
	"strings"
)

// Heavy reports whether one command needs a turn. argv is the command's
// words with wrappers such as `ao lado heavy --` already cut off; splitting a
// shell line into commands is the caller's job. planCommands are the plan's
// test_commands, split the same way.
//
// A known tool decides by its own rule: a whole build, a whole test run, or a
// container or integration test that no filter narrows is heavy, and a run
// narrowed to some packages, files or tests is not, even when the plan lists
// it, so the tests a worker runs often do not wait behind a long build. A
// command no rule knows is heavy when the plan lists the same words. Commands
// that only look around or move about (cd, git, grep and the like) are never
// heavy. A package.json script is read by its name here; the hook reads its
// content first (Judge, PackageScript) and comes here when that decides
// nothing.
func Heavy(argv []string, planCommands [][]string) bool {
	switch Judge(argv) {
	case VerdictHeavy:
		return true
	case VerdictLight:
		return false
	case VerdictUnknown:
	}
	argv = withoutAssignments(argv)
	for _, planned := range planCommands {
		if sameCommand(argv, planned) {
			return true
		}
	}
	return false
}

// Judge is what the tool rules alone say about one command, with no plan:
// heavy, light, or unknown when no rule knows it. A command that only looks
// around or moves about is light. The hook judges a package.json script's
// commands by it (issue #264 in the LJY981008 fork, #118 here).
func Judge(argv []string) Verdict {
	argv = withoutAssignments(argv)
	if len(argv) == 0 {
		return VerdictLight
	}
	program := programName(argv[0])
	if neverHeavy[program] {
		return VerdictLight
	}
	return toolVerdict(program, argv[1:])
}

// Verdict is what a rule says about a command.
type Verdict int

// The verdicts a rule gives. Light is only for what a rule knows to be narrow or
// no build: the plan is not asked about it, so a guess is unknown.
const (
	VerdictUnknown Verdict = iota
	VerdictLight
	VerdictHeavy
)

func heavyIf(heavy bool) Verdict {
	if heavy {
		return VerdictHeavy
	}
	return VerdictLight
}

// AllOf is the verdict on commands that all run: one heavy command makes them
// heavy, and they are light only when every one is.
func AllOf(verdicts []Verdict) Verdict {
	if slices.Contains(verdicts, VerdictHeavy) {
		return VerdictHeavy
	}
	if slices.Contains(verdicts, VerdictUnknown) {
		return VerdictUnknown
	}
	return VerdictLight
}

// neverHeavy are programs that are not builds or tests, even when a plan's
// test_commands line holds them (`cd backend && …`, `git diff --check`).
var neverHeavy = setOf(
	".", "[", "ao", "awk", "basename", "cat", "cd", "chmod", "cmp", "command", "cp", "curl",
	"date", "df", "diff", "dirname", "du", "echo", "egrep", "exit", "export", "false", "fgrep",
	"find", "gh", "git", "glab", "grep", "head", "jq", "kill", "ln", "ls", "mkdir", "mv",
	"popd", "printf", "ps", "pushd", "pwd", "read", "rg", "rm", "rmdir", "sed", "set",
	"sleep", "sort", "source", "stat", "tail", "tar", "tee", "test", "touch", "true", "type",
	"uniq", "unset", "unzip", "wc", "wget", "which", "zip",
)

func setOf(words ...string) map[string]bool {
	set := make(map[string]bool, len(words))
	for _, word := range words {
		set[word] = true
	}
	return set
}

// programName is a program's file name in lower case without a Windows
// launcher extension, so `./gradlew`, `gradlew.bat` and `C:\x\GRADLEW.BAT`
// all read "gradlew".
func programName(program string) string {
	name := strings.ToLower(baseName(program))
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		if trimmed, ok := strings.CutSuffix(name, ext); ok {
			return trimmed
		}
	}
	return name
}

// withoutAssignments drops leading NAME=value words, which set the
// command's environment.
func withoutAssignments(argv []string) []string {
	for len(argv) > 0 && isAssignment(argv[0]) {
		argv = argv[1:]
	}
	return argv
}

func isAssignment(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		letter := r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
		digit := i > 0 && r >= '0' && r <= '9'
		if !letter && !digit {
			return false
		}
	}
	return true
}

// sameCommand compares a command with a planned one word for word, reading
// the program by programName.
func sameCommand(argv, planned []string) bool {
	planned = withoutAssignments(planned)
	if len(planned) == 0 || len(planned) != len(argv) || programName(planned[0]) != programName(argv[0]) {
		return false
	}
	return slices.Equal(argv[1:], planned[1:])
}

func toolVerdict(program string, args []string) Verdict {
	if strings.HasPrefix(program, "python3.") {
		program = "python3"
	}
	if valued, ok := launcherValued[program]; ok {
		launched, rest := subcommand(args, valued)
		if program == "taskset" {
			launched, rest = subcommand(rest, nil) // the first word is the CPU mask
		}
		return Judge(slices.Concat([]string{launched}, rest))
	}
	switch program {
	case "go":
		return goVerdict(args)
	case "gradlew", "gradle":
		return gradleVerdict(args)
	case "mvn", "mvnw", "mvnd":
		return mavenVerdict(args)
	case "npm", "pnpm", "yarn", "bun":
		return packageManagerVerdict(program, args)
	case "npx":
		return npxVerdict("npm", args)
	case "pnpx":
		return npxVerdict("pnpm", args)
	case "bunx":
		return npxVerdict("bun", args)
	case "run-s", "run-p", "npm-run-all":
		if slices.ContainsFunc(args, heavyScript) {
			return VerdictHeavy
		}
	case "uv", "poetry", "pipenv":
		if sub, rest := subcommand(args, uvValued); sub == "run" {
			// A project's own script comes first, so "test" is not the shell's.
			script, words := subcommand(rest, uvValued)
			return toolVerdict(programName(script), words)
		}
	case "vitest", "jest", "mocha", "playwright":
		return runnerVerdict(program, args)
	case "pytest":
		return pytestVerdict(args)
	case "python", "python3", "py":
		module, rest := subcommand(args, pythonValued)
		if module == "pytest" && slices.ContainsFunc(args[:len(args)-len(rest)], pythonModuleOption) {
			return pytestVerdict(rest)
		}
	case "cargo":
		return cargoVerdict(args)
	case "dotnet":
		return dotnetVerdict(args)
	case "bazel", "bazelisk":
		return bazelVerdict(args)
	case "tsc", "tsgo":
		return VerdictLight
	case "node":
		return nodeVerdict(args)
	case "vite", "next":
		return heavyIfFirst(args, "build")
	case "electron-forge":
		return heavyIfFirst(args, "package", "make", "publish")
	case "webpack", "webpack-cli":
		return webpackVerdict(args)
	case "electron-builder":
		return VerdictHeavy
	}
	return VerdictUnknown
}

// subcommand is the first word of args that is not an option, and the words
// after it: a tool's own options may come first, as in `go -C backend test`
// and `cargo +nightly test`.
func subcommand(args []string, valued map[string]bool) (string, []string) {
	for i := 0; i < len(args); i++ {
		switch word := args[i]; {
		case valued[word]:
			i++
		case strings.HasPrefix(word, "-") || strings.HasPrefix(word, "+"):
		default:
			return word, args[i+1:]
		}
	}
	return "", nil
}

// launcherValued are the options of each launcher that take the next word. The
// hook cuts env and time itself, but not by their path.
var launcherValued = map[string]map[string]bool{
	"cross-env": nil,
	"env":       setOf("-u", "--unset", "-C", "--chdir"),
	"ionice":    setOf("-c", "--class", "-n", "--classdata"),
	"setsid":    nil,
	"stdbuf":    setOf("-i", "--input", "-o", "--output", "-e", "--error"),
	"taskset":   nil,
	"time":      setOf("-f", "--format", "-o", "--output"),
	"xvfb-run": setOf("-e", "--error-file", "-f", "--auth-file", "-n", "--server-num", "-p", "--xauth-protocol",
		"-s", "--server-args", "-w", "--wait"),
}

var uvValued = setOf(
	"--with", "--with-editable", "--with-requirements", "--extra", "--group", "--only-group", "--no-group",
	"-p", "--python", "--package", "--directory", "--project", "--env-file", "--index", "--default-index",
	"-C", "-P",
)

var pythonValued = setOf("-X", "-W")

// pythonModuleOption is -m, alone or at the end of joined flags as in -Im.
func pythonModuleOption(word string) bool {
	return strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "--") && strings.HasSuffix(word, "m")
}

// parsed is a command line split by a tool's options.
type parsed struct {
	positional []string
	flags      []string
	// afterDashes are the words after a lone "--".
	afterDashes []string
}

// parseArgs is readOptions for a tool whose options that take a value are
// valued.
func parseArgs(args []string, valued map[string]bool) parsed {
	return readOptions(args, listed(valued))
}

// readOptions splits args into positionals and options. An option takes
// reports as valued reads the next word as its value, unless it carries
// "=value" or that word is an option too. A switch reads a "true" or "false"
// of its own. "." and a "**" pattern name the whole folder, so they are left
// out of the positionals.
func readOptions(args []string, takes func(option string) bool) parsed {
	var p parsed
	for i := 0; i < len(args); i++ {
		word := args[i]
		switch {
		case word == "--":
			p.afterDashes = args[i+1:]
			return p
		case strings.HasPrefix(word, "-") && len(word) > 1:
			p.flags = append(p.flags, word)
			if i+1 < len(args) && takesNext(word, args[i+1], takes) {
				i++
			}
		case word == "." || word == "./" || strings.Contains(word, "**"):
		default:
			p.positional = append(p.positional, word)
		}
	}
	return p
}

func takesNext(option, next string, takes func(option string) bool) bool {
	if strings.Contains(option, "=") || strings.HasPrefix(next, "-") && len(next) > 1 {
		return false
	}
	return takes(option) || next == "true" || next == "false"
}

// pastDashes reads the words after a lone "--" as options and files too.
// npm exec, yarn and pnpm 7 to 9 drop the "--" before the tool sees it, so an
// option there narrows nothing and a package pattern there still counts.
func (p parsed) pastDashes(takes func(option string) bool) parsed {
	for len(p.afterDashes) > 0 {
		rest := readOptions(p.afterDashes, takes)
		p = parsed{slices.Concat(p.positional, rest.positional), slices.Concat(p.flags, rest.flags), rest.afterDashes}
	}
	return p
}

// has reports whether one of names was given, alone or as name=value.
func (p parsed) has(names ...string) bool {
	for _, flag := range p.flags {
		option, _, _ := strings.Cut(flag, "=")
		if slices.Contains(names, option) || strings.HasPrefix(option, "--") && slices.Contains(names, camelOption(option)) {
			return true
		}
	}
	return false
}

var goValued = setOf(
	"-C", "-asmflags", "-bench", "-benchtime", "-blockprofile", "-count", "-covermode", "-coverpkg",
	"-coverprofile", "-cpu", "-cpuprofile", "-exec", "-fuzz", "-fuzztime", "-gcflags", "-ldflags",
	"-list", "-memprofile", "-mod", "-modfile", "-mutexprofile", "-o", "-outputdir", "-overlay",
	"-p", "-parallel", "-pgo", "-pkgdir", "-run", "-shuffle", "-skip", "-tags", "-timeout",
	"-toolexec", "-trace",
)

// goVerdict: build, test, vet and install are heavy over a `...` pattern or a
// name for many packages, such as `all`, and narrow over named packages.
func goVerdict(args []string) Verdict {
	sub, rest := subcommand(args, goValued)
	switch sub {
	case "build", "test", "vet", "install":
	default:
		return VerdictUnknown
	}
	if i := slices.Index(rest, "-args"); i >= 0 {
		rest = rest[:i]
	}
	for _, pkg := range parseArgs(rest, goValued).pastDashes(listed(goValued)).positional {
		if strings.Contains(pkg, "...") || slices.Contains([]string{"all", "work", "std", "cmd"}, pkg) {
			return VerdictHeavy
		}
	}
	return VerdictLight
}

var gradleValued = setOf(
	"-x", "--exclude-task", "--tests", "-p", "--project-dir", "-I", "--init-script", "-c",
	"--settings-file", "-g", "--gradle-user-home", "--console", "--max-workers", "--warning-mode",
	"-b", "--build-file", "--include-build", "--priority", "-D", "-P", "--system-prop", "--project-prop",
)

// gradleVerdict: build, check and the assemble and bundle tasks are heavy. A
// test task, or one whose name says container or integration, is heavy unless
// --tests comes right after it, before the next task: Gradle applies --tests to
// the task before it only, so `test integrationTest --tests X` still runs every
// unit test. Any other task but clean, and the build's default tasks when none
// is named, are for the plan to say.
func gradleVerdict(args []string) Verdict {
	tasks := gradleTasks(args)
	if len(tasks) == 0 {
		return VerdictUnknown
	}
	var verdicts []Verdict
	for _, task := range tasks {
		name := strings.ToLower(task.name[strings.LastIndex(task.name, ":")+1:])
		switch {
		case name == "clean":
		case strings.HasPrefix(name, "assemble") || strings.HasPrefix(name, "bundle") ||
			slices.Contains([]string{"build", "check", "buildneeded", "builddependents", "connectedcheck"}, name):
			return VerdictHeavy
		case strings.Contains(name, "container") || strings.Contains(name, "integration") ||
			strings.HasSuffix(name, "test") || strings.HasSuffix(name, "tests"):
			verdicts = append(verdicts, heavyIf(!task.filtered))
		default:
			verdicts = append(verdicts, VerdictUnknown)
		}
	}
	return AllOf(verdicts)
}

// gradleTask is a task a Gradle command line names, and whether a --tests
// follows it before the next task.
type gradleTask struct {
	name     string
	filtered bool
}

// gradleTasks reads the tasks of a Gradle command line in order.
func gradleTasks(args []string) []gradleTask {
	var tasks []gradleTask
	for i := 0; i < len(args); i++ {
		word := args[i]
		switch {
		case word == "--":
			continue
		case word == "--tests" || strings.HasPrefix(word, "--tests="):
			if len(tasks) > 0 {
				tasks[len(tasks)-1].filtered = true
			}
			if word == "--tests" {
				i++
			}
		case strings.HasPrefix(word, "-") && len(word) > 1:
			if gradleValued[word] {
				i++
			}
		default:
			tasks = append(tasks, gradleTask{name: word})
		}
	}
	return tasks
}

var mavenValued = setOf("-pl", "--projects", "-f", "--file", "-s", "--settings", "-T", "--threads", "-rf", "--resume-from", "-P", "--activate-profiles")

// mavenVerdict: a phase that runs the tests or packages is heavy unless
// -Dtest or -pl narrows it. -Dtest leaves the integration tests of the later
// phases whole, and -Dit.test the unit tests. Any other goal but clean, and the
// default goal when none is named, are for the plan to say.
func mavenVerdict(args []string) Verdict {
	p := parseArgs(args, mavenValued)
	if p.has("-pl", "--projects") {
		return VerdictLight
	}
	units, integration := p.has("-Dtest"), p.has("-Dit.test", "-DskipITs")
	goals := p.pastDashes(listed(mavenValued)).positional
	if len(goals) == 0 {
		return VerdictUnknown
	}
	var verdicts []Verdict
	for _, goal := range goals {
		switch goal {
		case "clean":
		case "test", "package":
			verdicts = append(verdicts, heavyIf(!units))
		case "verify", "install", "deploy", "integration-test":
			verdicts = append(verdicts, heavyIf(!units || !integration))
		default:
			verdicts = append(verdicts, VerdictUnknown)
		}
	}
	return AllOf(verdicts)
}

// heavyScripts are package.json scripts heavy by name.
var heavyScripts = setOf("test", "build", "e2e", "lint", "check", "ci", "verify")

// packageManagerVerdict reads `npm test`, `npm run <script>`, `yarn <script>`
// and the exec forms. A heavy script is heavy unless more words may narrow it;
// that and another script are for the plan to say. The words after a "--" the
// script gets do not narrow it: vitest picks no file there. A name that is no
// heavy script may be a tool pnpm, yarn and bun start from node_modules.
func packageManagerVerdict(manager string, args []string) Verdict {
	valued := managerValued(manager)
	script, words := subcommand(args, valued)
	switch script {
	case "test", "t", "tst":
		if manager == "bun" {
			return runnerVerdict(manager, words)
		}
		script = "test"
	case "run", "run-script":
		script, words = subcommand(words, valued)
	case "exec", "dlx", "x":
		return npxVerdict(manager, words)
	case "workspace":
		if manager == "yarn" && len(words) > 0 {
			return packageManagerVerdict(manager, words[1:])
		}
		return VerdictUnknown
	case "workspaces":
		if i := slices.Index(words, "run"); manager == "yarn" && i >= 0 {
			return packageManagerVerdict(manager, words[i:])
		}
		return VerdictUnknown
	default:
		if manager == "npm" {
			return VerdictUnknown
		}
	}
	if !heavyScript(script) {
		if manager == "npm" {
			return VerdictUnknown
		}
		return toolVerdict(programName(script), words)
	}
	if call, ok := PackageScript(slices.Concat([]string{manager}, args)); ok {
		words = call.Args
	}
	if len(readOptions(withoutVariadic(words, anyRunnerVariadic), anyRunnerTakes).positional) > 0 {
		return VerdictUnknown
	}
	return VerdictHeavy
}

func heavyScript(script string) bool {
	if heavyScripts[script] {
		return true
	}
	for _, prefix := range []string{"test:", "build:", "e2e:"} {
		if strings.HasPrefix(script, prefix) {
			return true
		}
	}
	return false
}

// npxVerdict skips the options of npx, or of manager's exec, and reads the
// program it starts. The line of `npx -c` is the caller's to split (ShellLine).
func npxVerdict(manager string, args []string) Verdict {
	valued := managerValued(manager)
	for i := 0; i < len(args); i++ {
		word := args[i]
		switch {
		case word == "-p" || word == "--package" || valued[word]:
			i++
		case word == "-c" || word == "--call" || word == "--shell-mode":
			return VerdictUnknown
		case strings.HasPrefix(word, "-"):
		default:
			program := programName(word)
			if at := strings.LastIndex(program, "@"); at > 0 {
				program = program[:at]
			}
			return toolVerdict(program, args[i+1:])
		}
	}
	return VerdictUnknown
}

var pytestValued = setOf(
	"-k", "-m", "-c", "--config-file", "--rootdir", "--confcutdir", "-p", "-n", "--numprocesses", "--dist",
	"--maxprocesses", "--maxfail", "--tb", "-r", "-W", "--pythonwarnings", "-o", "--override-ini", "--color",
	"--junitxml", "--junit-xml", "--junitprefix", "--junit-prefix", "--basetemp", "--import-mode", "--ignore",
	"--ignore-glob", "--deselect", "--durations", "--durations-min", "--timeout", "--timeout-method",
	"--reruns", "--reruns-delay", "--cov", "--cov-report", "--cov-config", "--cov-context",
	"--cov-fail-under", "--show-capture", "--log-level", "--log-cli-level", "--log-file", "--log-file-level",
	"--html", "--max-warnings", "--debug", "--verbosity", "--report-chars", "--code-highlight", "--pdbcls",
	"--capture", "--pastebin", "--assert", "--doctest-report", "--doctest-glob", "--cache-show", "--lfnf",
	"--last-failed-no-failures", "--log-format", "--log-date-format", "--log-cli-format",
	"--log-cli-date-format", "--log-file-mode", "--log-file-format", "--log-file-date-format",
	"--log-auto-indent", "--log-disable", "--ds", "--dc", "--alluredir", "--asyncio-mode",
	"--max-worker-restart", "--ramp", "--tx", "--px", "--testrunuid", "--maxschedchunk", "--timeout_method",
	"--session-timeout", "--cov-precision", "--css", "--force-reruns", "--only-rerun",
	"--reruns-delay-backoff-factor", "--rerun-except", "--rerun-exclude-path", "--reruns-mode",
	"--max-suite-reruns",
)

// pytestVerdict: pytest with no paths and no -k runs everything.
func pytestVerdict(args []string) Verdict {
	p := parseArgs(args, pytestValued).pastDashes(listed(pytestValued))
	return heavyIf(len(p.positional) == 0 && !p.has("-k", "--lf", "--last-failed", "--co", "--collect-only", "--collectonly",
		"-h", "--help", "-V", "--version"))
}

var cargoValued = setOf(
	"-p", "--package", "--bin", "--test", "--bench", "--example", "--features", "-F", "--target",
	"-j", "--jobs", "--manifest-path", "--profile", "--target-dir", "--exclude", "--color",
	"--message-format", "--config", "-Z", "-C", "--lockfile-path", "-m", "--artifact-dir",
)

// cargoTestValued are the options of the test program cargo starts, which
// follow the "--".
var cargoTestValued = setOf("--test-threads", "--skip", "--format", "--logfile", "--color", "--shuffle-seed", "-Z")

// cargoVerdict: build, test, check, clippy and bench are heavy unless a
// package, a target or a test filter narrows them. After the "--" only test
// and bench take a filter; clippy hands those words to the compiler.
func cargoVerdict(args []string) Verdict {
	sub, rest := subcommand(args, cargoValued)
	switch sub {
	case "build", "b", "test", "t", "check", "c", "clippy", "bench":
	default:
		return VerdictUnknown
	}
	p := parseArgs(rest, cargoValued)
	filtered := slices.Contains([]string{"test", "t", "bench"}, sub) && len(parseArgs(p.afterDashes, union(cargoValued, cargoTestValued)).positional) > 0
	narrowed := len(p.positional) > 0 || filtered ||
		p.has("-p", "--package", "--bin", "--test", "--bench", "--example", "--lib", "--doc", "-h", "--help")
	return heavyIf(!narrowed)
}

// dotnetVerdict: build, test and publish are heavy unless --filter narrows
// the tests.
func dotnetVerdict(args []string) Verdict {
	if len(args) == 0 {
		return VerdictUnknown
	}
	switch args[0] {
	case "build", "test", "publish":
	default:
		return VerdictUnknown
	}
	return heavyIf(!parseArgs(args[1:], setOf("--filter")).has("--filter"))
}

var bazelValued = setOf("--output_base", "--output_user_root", "--bazelrc", "--host_jvm_args", "--server_javabase")

// bazelVerdict: build and test over a `...` or `:all` target are heavy.
func bazelVerdict(args []string) Verdict {
	sub, rest := subcommand(args, bazelValued)
	switch sub {
	case "build", "test":
	default:
		return VerdictUnknown
	}
	targets := parseArgs(rest, nil).pastDashes(listed(nil)).positional
	if len(targets) == 0 {
		return VerdictUnknown
	}
	for _, target := range targets {
		if strings.Contains(target, "...") || strings.HasSuffix(target, ":all") || strings.HasSuffix(target, ":*") {
			return VerdictHeavy
		}
	}
	return VerdictLight
}

var nodeValued = setOf("-r", "--require", "--import", "--loader", "--experimental-loader", "--env-file", "-C", "--conditions")

// nodeVerdict: `node --test` runs the built-in test runner, light as tsc is,
// and `node --run` a script. A tool started by its file in node_modules is
// that tool; any other file may be a build script, for the plan to say.
func nodeVerdict(args []string) Verdict {
	file, rest := subcommand(args, nodeValued)
	options := args[:len(args)-len(rest)]
	switch {
	case slices.Contains(options, "--test"):
		return VerdictLight
	case slices.Contains(options, "--run"):
		return packageManagerVerdict("npm", slices.Concat([]string{"run", file, "--"}, rest))
	case strings.Contains(file, "node_modules/"):
		name := programName(file)
		return toolVerdict(strings.TrimSuffix(name, filepath.Ext(name)), rest)
	}
	return VerdictUnknown
}

var bundlerValued = setOf(
	"-c", "--config", "-m", "--mode", "-l", "--logLevel", "--base", "--configLoader", "-f", "--filter",
)

// heavyIfFirst: a bundler or packager is heavy when its first word is one of
// commands; its dev server and anything else are for the plan to say.
func heavyIfFirst(args []string, commands ...string) Verdict {
	p := parseArgs(args, bundlerValued).pastDashes(listed(bundlerValued))
	if len(p.positional) > 0 && slices.Contains(commands, p.positional[0]) {
		return VerdictHeavy
	}
	return VerdictUnknown
}

// webpackVerdict: webpack bundles the whole app unless it serves or watches.
func webpackVerdict(args []string) Verdict {
	p := parseArgs(args, nil)
	if len(p.positional) > 0 && (p.positional[0] == "serve" || p.positional[0] == "watch") ||
		p.has("--watch", "-w", "--help", "-h", "--version", "-v") {
		return VerdictUnknown
	}
	return VerdictHeavy
}
