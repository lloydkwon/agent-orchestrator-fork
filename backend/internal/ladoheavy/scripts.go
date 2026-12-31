package ladoheavy

// LADO fork: the pure parts of judging a package.json script by what it runs
// (docs/LJY-PRD/TDD.md §5.13; issue #264 in the LJY981008 fork, #118 here).
// PackageScript reads which script a package manager command runs, and
// PackageScripts reads a package.json's scripts with a size bound. Following
// the scripts through a shell line is the hook's job (cli).

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// MaxPackageJSON bounds the package.json the hook reads.
const MaxPackageJSON = 1 << 20

// ScriptCall is a package manager command that runs a package.json script.
type ScriptCall struct {
	// Manager is npm, pnpm, yarn or bun.
	Manager string
	// Dir is the folder a --prefix, -C, --dir or --cwd option names, as
	// written; "" when none does.
	Dir string
	// Script is the script's name.
	Script string
	// Args are the words the manager appends to the script's command.
	Args []string
	// Workspace is set when an option picks workspace packages (-w,
	// --filter, -r and the like): which folder runs the script is unknown.
	Workspace bool
	// ByName is set for `pnpm <name>`, `yarn <name>` and `bun <name>`, which
	// run a script only when the package.json has one of that name.
	ByName bool
}

// scriptFolderOptions name the folder whose package.json the manager reads.
var scriptFolderOptions = setOf("--prefix", "-C", "--dir", "--cwd")

// scriptWorkspaceOptions pick workspace packages; the first group takes a
// value.
var (
	scriptWorkspaceValued = setOf("-w", "--workspace", "--filter", "-F", "--filter-prod")
	scriptWorkspaceFlags  = setOf("--workspaces", "-ws", "-r", "--recursive", "--include-workspace-root")
)

// scriptValuedOptions are the managers' other options that take the next
// word as their value.
var scriptValuedOptions = setOf("--loglevel", "--userconfig", "--cache", "--registry", "--reporter", "--network-concurrency", "--workspace-concurrency")

// managerCommands are the managers' own commands, which `pnpm <name>`,
// `yarn <name>` and `bun <name>` run before any script of that name.
var managerCommands = setOf(
	"add", "audit", "bin", "cache", "ci", "config", "create", "dedupe", "dlx", "env", "exec",
	"help", "i", "import", "info", "init", "install", "link", "list", "login", "logout", "ls",
	"outdated", "pack", "patch", "prune", "publish", "rebuild", "remove", "rm", "root", "set", "store",
	"unlink", "up", "update", "upgrade", "version", "view", "whoami", "why", "x",
)

// bunCommands are bun's own commands besides those of managerCommands.
var bunCommands = setOf("build", "pm", "repl", "upgrade")

// PackageScript reads argv as a package manager command that runs a script
// of a package.json: `npm test`, `npm run <name>`, `pnpm <name>` and the
// like. It reports false for any other command, `npm install`, `npx` and
// `bun test` (bun's own runner) among them.
func PackageScript(argv []string) (ScriptCall, bool) {
	argv = withoutAssignments(argv)
	if len(argv) == 0 {
		return ScriptCall{}, false
	}
	call := ScriptCall{Manager: programName(argv[0])}
	switch call.Manager {
	case "npm", "pnpm", "yarn", "bun":
	default:
		return ScriptCall{}, false
	}
	args := argv[1:]
	i := call.skipOptions(args, 0)
	if i >= len(args) {
		return ScriptCall{}, false
	}
	sub, rest := args[i], args[i+1:]
	switch {
	case sub == "test" || sub == "t" || sub == "tst":
		if call.Manager == "bun" {
			return ScriptCall{}, false
		}
		call.Script = "test"
	case sub == "run" || sub == "run-script":
		j := call.skipOptions(rest, 0)
		if j >= len(rest) {
			return ScriptCall{}, false
		}
		call.Script, rest = rest[j], rest[j+1:]
	case call.Manager == "npm":
		return ScriptCall{}, false
	case call.Manager == "yarn" && (sub == "workspace" || sub == "workspaces"):
		call.Workspace = true
		return call, true
	case managerCommands[sub] || testRunners[sub] || strings.HasPrefix(sub, "-") || call.Manager == "bun" && bunCommands[sub]:
		return ScriptCall{}, false
	default:
		call.Script, call.ByName = sub, true
	}
	call.Args = call.scriptArgs(rest)
	return call, true
}

// skipOptions reads the manager's options from args[i] on and returns the
// index of the first other word.
func (c *ScriptCall) skipOptions(args []string, i int) int {
	for ; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") || args[i] == "-" || args[i] == "--" {
			return i
		}
		i = c.option(args, i)
	}
	return i
}

// option reads the option at args[i] and returns the index of its last
// word: the option's own, or its value's.
func (c *ScriptCall) option(args []string, i int) int {
	name, value, inline := strings.Cut(args[i], "=")
	valued := false
	switch {
	case scriptFolderOptions[name]:
		valued = true
	case scriptWorkspaceValued[name]:
		c.Workspace, valued = true, true
	case scriptWorkspaceFlags[name]:
		c.Workspace = true
	case scriptValuedOptions[name]:
		valued = true
	}
	if !valued || inline {
		if scriptFolderOptions[name] {
			c.Dir = value
		}
		return i
	}
	if i+1 < len(args) {
		i++
		if scriptFolderOptions[name] {
			c.Dir = args[i]
		}
	}
	return i
}

// scriptArgs are the words a manager appends to the script's command. npm
// takes options for itself up to a lone "--" and passes the other words;
// the others pass every word after the script's name, pnpm the "--" too.
func (c *ScriptCall) scriptArgs(rest []string) []string {
	if c.Manager != "npm" {
		if len(rest) > 0 && rest[0] == "--" && c.Manager != "pnpm" {
			rest = rest[1:]
		}
		return rest
	}
	var out []string
	for i := 0; i < len(rest); i++ {
		switch word := rest[i]; {
		case word == "--":
			return append(out, rest[i+1:]...)
		case strings.HasPrefix(word, "-") && word != "-":
			i = c.option(rest, i)
		default:
			out = append(out, word)
		}
	}
	return out
}

// FindPackageDir is the nearest folder from dir up that holds a
// package.json, as a package manager finds the package it runs in.
func FindPackageDir(dir string) (string, bool) {
	dir = filepath.Clean(dir)
	for {
		if _, err := os.Lstat(filepath.Join(dir, "package.json")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// PackageScripts reads the scripts of the package.json in dir. It opens the
// file without blocking and checks the file it opened, so a named pipe fails
// at once, and reads at most MaxPackageJSON bytes.
func PackageScripts(dir string) (map[string]string, error) {
	path := filepath.Join(dir, "package.json")
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.Errorf("lado heavy: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Errorf("lado heavy: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Errorf("lado heavy: %s is not a regular file", path)
	}
	if info.Size() > MaxPackageJSON {
		return nil, errors.Errorf("lado heavy: %s is over %d bytes", path, MaxPackageJSON)
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxPackageJSON+1))
	if err != nil {
		return nil, errors.Errorf("lado heavy: read %s: %w", path, err)
	}
	if len(data) > MaxPackageJSON {
		return nil, errors.Errorf("lado heavy: %s is over %d bytes", path, MaxPackageJSON)
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, errors.Errorf("lado heavy: read %s: %w", path, err)
	}
	return pkg.Scripts, nil
}
