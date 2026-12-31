package cli

// LADO fork (docs/LJY-PRD/TDD.md §5.13; issue #264 in the LJY981008 fork, #118
// here): the heavy-run hook judges a package.json script by the commands it
// runs, not by its name. It reads the script's pre, body and post lines as
// shell lines, follows the scripts they call, and judges each command by the
// same tool rules (ladoheavy.Judge). It only reads package.json files and never
// runs a script. Whatever it cannot read or decide gives VerdictUnknown, and
// the hook then falls back to the name rule and the plan (ladoheavy.Heavy), so
// it is never worse than before.

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/ladoheavy"
)

// ladoMaxScripts bounds the scripts one hook call reads.
const ladoMaxScripts = 64

// ladoScriptJudge judges the package.json scripts of one hook call.
type ladoScriptJudge struct {
	// files caches each package.json read in this hook call; a nil map is
	// one that could not be read.
	files map[string]map[string]string
	// read counts the script lines judged in this hook call.
	read int
	// open holds the (folder, script) pairs being followed.
	open map[string]bool
	// gaveUp is set when a loop or a limit stops the judging of a command.
	gaveUp bool
}

func newLadoScriptJudge() *ladoScriptJudge {
	return &ladoScriptJudge{files: map[string]map[string]string{}, open: map[string]bool{}}
}

// command judges words, run in dir ("" when unknown), by the content of the
// package.json script it runs. It is VerdictUnknown for a command that runs
// no script and for a script it cannot read or decide.
func (j *ladoScriptJudge) command(words []string, dir string) ladoheavy.Verdict {
	call, ok := ladoheavy.PackageScript(words)
	if !ok || call.Workspace {
		return ladoheavy.VerdictUnknown
	}
	j.gaveUp = false
	verdict, _ := j.script(call, dir, 0)
	if j.gaveUp {
		return ladoheavy.VerdictUnknown
	}
	return verdict
}

// script judges one script call; found is false when no package.json or no
// script of that name could be read.
func (j *ladoScriptJudge) script(call ladoheavy.ScriptCall, dir string, depth int) (ladoheavy.Verdict, bool) {
	pkgDir, ok := ladoScriptPackageDir(call.Dir, dir)
	if !ok {
		return ladoheavy.VerdictUnknown, false
	}
	scripts := j.scripts(pkgDir)
	body, found := scripts[call.Script]
	if !found {
		return ladoheavy.VerdictUnknown, false
	}
	key := pkgDir + "\x00" + call.Script
	if j.open[key] || depth > ladoMaxCommandDepth {
		j.gaveUp = true
		return ladoheavy.VerdictUnknown, true
	}
	j.open[key] = true
	defer delete(j.open, key)
	var verdicts []ladoheavy.Verdict
	for _, part := range []struct {
		name string
		args []string
	}{{"pre" + call.Script, nil}, {call.Script, call.Args}, {"post" + call.Script, nil}} {
		line, ok := scripts[part.name]
		if part.name == call.Script {
			line, ok = body, true
		}
		if !ok {
			continue
		}
		j.read++
		if j.read > ladoMaxScripts {
			j.gaveUp = true
			return ladoheavy.VerdictUnknown, true
		}
		verdicts = append(verdicts, j.line(line, pkgDir, depth+1, part.args))
	}
	return ladoCombineVerdicts(verdicts), true
}

// ladoScriptPackageDir is the folder whose package.json a script call reads:
// the folder its option names, or the nearest one with a package.json from
// dir up.
func ladoScriptPackageDir(option, dir string) (string, bool) {
	if option != "" {
		if strings.Contains(option, "$") || strings.HasPrefix(option, "~") {
			return "", false
		}
		if dir == "" && !filepath.IsAbs(option) {
			return "", false
		}
		return ladoJoinDir(dir, option), true
	}
	if dir == "" {
		return "", false
	}
	return ladoheavy.FindPackageDir(dir)
}

// scripts reads the scripts of the package.json in dir once per hook call.
func (j *ladoScriptJudge) scripts(dir string) map[string]string {
	if scripts, ok := j.files[dir]; ok {
		return scripts
	}
	scripts, err := ladoheavy.PackageScripts(dir)
	if err != nil {
		scripts = nil
	}
	j.files[dir] = scripts
	return scripts
}

// line judges one script line run in dir. args are the words the package
// manager appends to its last command.
func (j *ladoScriptJudge) line(line, dir string, depth int, args []string) ladoheavy.Verdict {
	if depth > ladoMaxCommandDepth {
		j.gaveUp = true
		return ladoheavy.VerdictUnknown
	}
	parsed, ok := ladoShellSplit(line)
	if !ok {
		return ladoheavy.VerdictUnknown
	}
	subshell, start := ladoHasSubshell(line), dir
	var verdicts []ladoheavy.Verdict
	for i, words := range parsed.commands {
		stripped := ladoStripShellPrefix(words)
		cmdDir := dir
		if ladoPrefixChangesDir(words[:len(words)-len(stripped)]) {
			cmdDir = ""
		}
		words = ladoStripCrossEnv(stripped)
		if _, wrapped := ladoHeavyWrapperInner(words); wrapped {
			verdicts = append(verdicts, ladoheavy.VerdictLight)
			continue
		}
		if len(words) == 0 {
			continue
		}
		if i == len(parsed.commands)-1 && len(args) > 0 {
			words = append(slices.Clone(words), args...)
		}
		var verdict ladoheavy.Verdict
		switch ladoProgram(words[0]) {
		case "cd", "pushd":
			dir = ladoHeavyChangeDir(dir, words[1:], subshell)
			verdict = ladoheavy.VerdictLight
		case "popd":
			dir = ""
			verdict = ladoheavy.VerdictLight
		case "bash", "sh", "zsh", "dash", "ksh":
			if script, ok := ladoShellScriptArg(words[1:]); ok {
				verdict = j.line(script, cmdDir, depth+1, nil)
			} else {
				verdict = ladoheavy.Judge(words)
			}
		case "eval":
			verdict = j.line(strings.Join(words[1:], " "), cmdDir, depth+1, nil)
		case "run-s", "run-p", "npm-run-all":
			verdict = j.runAll(words[1:], cmdDir, depth)
		default:
			verdict = j.call(words, cmdDir, depth)
		}
		verdicts = append(verdicts, verdict)
	}
	nestedDir := ""
	if dir == start {
		nestedDir = dir
	}
	for _, nested := range parsed.nested {
		verdicts = append(verdicts, j.line(nested, nestedDir, depth+1, nil))
	}
	return ladoCombineVerdicts(verdicts)
}

// call judges one command inside a script: a script it calls by its content,
// anything else by the tool rules as if typed alone.
func (j *ladoScriptJudge) call(words []string, dir string, depth int) ladoheavy.Verdict {
	call, ok := ladoheavy.PackageScript(words)
	if !ok || call.Workspace {
		return ladoheavy.Judge(words)
	}
	verdict, found := j.script(call, dir, depth)
	if !found {
		return ladoheavy.Judge(words)
	}
	return verdict
}

// runAll judges run-s, run-p and npm-run-all by the scripts they name. A
// pattern such as `build:*` is unknown.
func (j *ladoScriptJudge) runAll(args []string, dir string, depth int) ladoheavy.Verdict {
	var verdicts []ladoheavy.Verdict
	for _, word := range args {
		switch {
		case word == "--":
			return ladoCombineVerdicts(verdicts)
		case strings.HasPrefix(word, "-"):
			continue
		case strings.ContainsAny(word, "*?{[ "):
			verdicts = append(verdicts, ladoheavy.VerdictUnknown)
		default:
			verdicts = append(verdicts, j.call([]string{"npm", "run", word}, dir, depth))
		}
	}
	if len(verdicts) == 0 {
		return ladoheavy.VerdictUnknown
	}
	return ladoCombineVerdicts(verdicts)
}

// ladoCombineVerdicts: one heavy command makes a line heavy; it is light only
// when every command is.
func ladoCombineVerdicts(verdicts []ladoheavy.Verdict) ladoheavy.Verdict {
	if slices.Contains(verdicts, ladoheavy.VerdictHeavy) {
		return ladoheavy.VerdictHeavy
	}
	if slices.Contains(verdicts, ladoheavy.VerdictUnknown) {
		return ladoheavy.VerdictUnknown
	}
	return ladoheavy.VerdictLight
}

// ladoHeavyChangeDir follows cd or pushd from dir; it gives "" for a folder
// it cannot resolve: none, `-`, a variable, `~`, a stack entry, or a cd in a
// line with a subshell, whose reach it cannot tell.
func ladoHeavyChangeDir(dir string, args []string, subshell bool) string {
	for len(args) > 0 && len(args[0]) > 1 && strings.HasPrefix(args[0], "-") && args[0] != "--" {
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if dir == "" || subshell || len(args) == 0 {
		return ""
	}
	to := args[0]
	if to == "-" || strings.Contains(to, "$") || strings.HasPrefix(to, "~") || strings.HasPrefix(to, "+") {
		return ""
	}
	return ladoJoinDir(dir, to)
}

// ladoHasSubshell reports whether line opens a ( that is not a $( or $((
// substitution.
func ladoHasSubshell(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] == '(' && (i == 0 || line[i-1] != '$' && line[i-1] != '(') {
			return true
		}
	}
	return false
}

// ladoPrefixChangesDir reports whether the prefix words ladoStripShellPrefix
// cut off run the command in another folder (env -C, sudo -D and --chdir).
func ladoPrefixChangesDir(prefix []string) bool {
	for _, word := range prefix {
		if word == "-C" || word == "-D" || word == "--chdir" || strings.HasPrefix(word, "--chdir=") {
			return true
		}
	}
	return false
}

// ladoStripCrossEnv drops cross-env and the assignments it sets.
func ladoStripCrossEnv(words []string) []string {
	if len(words) == 0 || ladoProgram(words[0]) != "cross-env" {
		return words
	}
	words = words[1:]
	for len(words) > 0 && ladoAssignment(words[0]) {
		words = words[1:]
	}
	return words
}
