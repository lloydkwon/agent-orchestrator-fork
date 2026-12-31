package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ladoHeavyScriptsTree writes package.json files under root; files maps a
// folder relative to root to its scripts.
func ladoHeavyScriptsTree(t *testing.T, root string, files map[string]map[string]string) {
	t.Helper()
	for dir, scripts := range files {
		data, err := json.Marshal(map[string]any{"name": "x", "scripts": scripts})
		if err != nil {
			t.Fatal(err)
		}
		full := filepath.Join(root, filepath.FromSlash(dir))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(full, "package.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// ladoHeavyScriptsRefused runs the hook on command in cwd, in the background
// with the longest timeout, so it refuses only a heavy command outside a turn.
func ladoHeavyScriptsRefused(t *testing.T, cwd, command string) bool {
	t.Helper()
	input := map[string]any{"command": command, "run_in_background": true, "timeout": ladoHeavyTimeoutMS}
	payload, err := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": cwd, "tool_input": input})
	if err != nil {
		t.Fatal(err)
	}
	reason := ladoHeavyGuardPayloadDecision(payload)
	if reason != "" && !strings.Contains(reason, "is a heavy build or test") {
		t.Fatalf("%q: unexpected refusal %q", command, reason)
	}
	return reason != ""
}

// ladoHeavyScriptsToday is the decision without script judging: the name
// rule and the plan alone.
func ladoHeavyScriptsToday(plan []string, cwd, command string) bool {
	data, _ := json.Marshal(plan)
	g := ladoHeavyGuard{plan: ladoHeavyPlanCommands(string(data))}
	return g.walk(command, false, nil, 0, cwd) && g.unwrapped != ""
}

func TestLadoHeavyScriptsRepoScripts(t *testing.T) {
	ladoHeavyGuardEnv(t, "npm run frontend:typecheck", "npm run build", "npm run typecheck")
	root := t.TempDir()
	ladoHeavyScriptsTree(t, root, map[string]map[string]string{
		".": {
			"lint":               "cd backend && go test ./... && go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 run --path-mode=abs",
			"frontend:typecheck": "npm --prefix frontend run typecheck",
			"product-ui:check":   "npm --prefix packages/product-ui run typecheck && npm --prefix packages/product-ui test && npm --prefix packages/product-ui run build",
		},
		"frontend": {
			"typecheck":    "tsgo --noEmit",
			"build":        "npm run package",
			"package":      "electron-forge package",
			"make":         "electron-forge make",
			"prepackage":   "node ./scripts/prepare-package.mjs",
			"premake":      "node ./scripts/prepare-package.mjs",
			"test":         "vitest run --config vite.renderer.config.ts",
			"build:daemon": "node ./scripts/build-daemon.mjs",
		},
		"packages/cloud-client": {
			"build": "tsgo -p tsconfig.json",
			"test":  "vitest run",
		},
		"web": {"test": "jest"},
		"packages/product-ui": {
			"typecheck": "tsgo --noEmit",
			"build":     "vite build --config vite.build.config.ts && tsgo -p tsconfig.build.json",
			"test":      "vitest run",
		},
	})
	frontend := filepath.Join(root, "frontend")
	src := filepath.Join(frontend, "src", "lib")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cwd, command string
		heavy        bool
	}{
		{root, "npm run lint", true},
		{root, "npm run frontend:typecheck", false},
		{root, "npm run product-ui:check", true},
		{frontend, "npm run typecheck", false},
		{src, "npm run typecheck", false},
		{frontend, "npm run build", true},
		{frontend, "npm run package", true},
		{frontend, "npm run make", true},
		{frontend, "npm run build:daemon", true},
		{frontend, "npm test", true},
		{frontend, "npm test -- src/a.test.ts", false},
		{root, "npm --prefix frontend test -- src/a.test.ts", false},
		{root, "cd frontend && npm run typecheck", false},
		{root, "cd frontend && npm run make", true},
		{root, "cd packages && cd product-ui && npm run build", true},
		{root, "pushd packages/cloud-client && npm run build", false},
		{root, "npm --prefix=packages/cloud-client run build", false},
		{root, "pnpm -C packages/cloud-client build", false},
		{root, "pnpm --dir packages/product-ui build", true},
		{root, "yarn --cwd frontend make", true},
		{filepath.Join(root, "packages", "cloud-client"), "pnpm build", false},
		{filepath.Join(root, "packages", "cloud-client"), "pnpm -w build", true},
		{root, "pnpm -C packages/cloud-client vite build", true},
		{root, "pnpm -C web test -- --coverage", true},
		{root, "pnpm -C web test -- src/a.test.ts", false},
		{root, "bun --cwd frontend run typecheck", false},
		{root, "npm --prefix " + filepath.ToSlash(frontend) + " run package", true},
	} {
		if got := ladoHeavyScriptsRefused(t, tc.cwd, tc.command); got != tc.heavy {
			t.Errorf("%s in %s: heavy = %v, want %v", tc.command, tc.cwd, got, tc.heavy)
		}
	}
}

func TestLadoHeavyScriptsContent(t *testing.T) {
	ladoHeavyGuardEnv(t, "npm test", "npm run build", "npm run typecheck", "npm run check")
	full, light := t.TempDir(), t.TempDir()
	ladoHeavyScriptsTree(t, full, map[string]map[string]string{
		".": {
			"typecheck":  "npm run build && tsc",
			"build":      "vite build",
			"test":       "node --test",
			"check":      "tsc --noEmit",
			"pretest:a":  "npm run package",
			"test:a":     "node --test",
			"test:b":     "node --test",
			"posttest:b": "electron-builder --linux",
			"package":    "electron-forge package",
			"chain":      "npm run step1",
			"step1":      "cross-env NODE_ENV=production run-s check step2",
			"step2":      "sh -c 'cd sub && npm run make'",
			"wrapped":    "ao lado heavy -- electron-forge make && tsc",
			"glob":       "run-p 'build:*'",
			"narrow":     "vitest run",
			"nested":     "echo $(npm run package)",
			"call":       "npx -c 'tsc && vitest run'",
			"playwright": "playwright test",
			"jest":       "tsc",
		},
		"sub": {"make": "electron-forge make"},
	})
	ladoHeavyScriptsTree(t, light, map[string]map[string]string{
		".": {"typecheck": "tsgo --noEmit", "build": "tsc -p .", "test": "node --test src"},
	})
	for _, tc := range []struct {
		cwd, command string
		heavy        bool
	}{
		{full, "npm run typecheck", true},
		{full, "npm test", false},
		{full, "npm run check", false},
		{full, "npm run test:a", true},
		{full, "npm run test:b", true},
		{full, "npm run chain", true},
		{full, "npm run wrapped", false},
		{full, "npm run glob", false},
		{full, "npm run narrow", true},
		{full, "npm run narrow -- a.test.ts", false},
		{full, "npm run nested", true},
		{full, "npm run call", true},
		{full, "pnpm playwright", true},
		{full, "pnpm jest", false},
		{full, "pnpm vitest run", true},
		{full, "pnpm vitest run a.test.ts", false},
		{light, "npm run typecheck", false},
		{light, "npm run build", false},
		{light, "npm test", false},
		{light, "FOO=1 npm test && npm run build", false},
	} {
		if got := ladoHeavyScriptsRefused(t, tc.cwd, tc.command); got != tc.heavy {
			t.Errorf("%s in %s: heavy = %v, want %v", tc.command, tc.cwd, got, tc.heavy)
		}
	}
}

func TestLadoHeavyScriptsFallBack(t *testing.T) {
	plan := []string{"npm run typecheck", "npm run loop", "npm run many", "npm run deep"}
	ladoHeavyGuardEnv(t, plan...)
	root := t.TempDir()
	many := make([]string, 70)
	for i := range many {
		many[i] = fmt.Sprintf("m%d", i)
	}
	scripts := map[string]string{
		"typecheck": "tsgo --noEmit",
		"release":   "vite build",
		"loop":      "npm run loop2",
		"loop2":     "npm run loop && vite build",
		"cycle":     "npm run cycle2",
		"cycle2":    "npm run cycle && electron-forge make",
		"many":      "run-s " + strings.Join(many, " "),
		"deep":      "npm run d1",
	}
	for i := range many {
		scripts[many[i]] = "tsc"
	}
	for i := 1; i < 9; i++ {
		scripts[fmt.Sprintf("d%d", i)] = fmt.Sprintf("npm run d%d", i+1)
	}
	scripts["d9"] = "tsc"
	ladoHeavyScriptsTree(t, root, map[string]map[string]string{".": scripts, "sub": {"release": "vite build"}})

	broken, big, folder, missing := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "package.json"), []byte(`{"scripts":{"typecheck":"tsc"`), 0o600); err != nil {
		t.Fatal(err)
	}
	padding := strings.Repeat(" ", 1<<20)
	if err := os.WriteFile(filepath.Join(big, "package.json"), []byte(`{"scripts":{"typecheck":"tsc"}}`+padding), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, "package.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		cwd, command string
		heavy        bool
	}{
		{missing, "npm run typecheck", true},
		{missing, "npm --prefix " + filepath.ToSlash(missing) + " run typecheck", false},
		{broken, "npm run typecheck", true},
		{big, "npm run typecheck", true},
		{folder, "npm run typecheck", true},
		{broken, "npm test", true},
		{root, "npm run nothing", false},
		{root, "npm run loop", true},
		{root, "npm run cycle", false},
		{root, "npm run many", true},
		{root, "npm run deep", true},
		{root, "cd - && npm run release", false},
		{root, "cd $HOME && npm run release", false},
		{root, "cd ~/x && npm run release", false},
		{root, "cd && npm run release", false},
		{root, "popd && npm run release", false},
		{root, "env -C sub npm run release", false},
		{root, "(cd sub && true) && npm run release", false},
		{root, "npm -w sub run release", false},
		{root, "npm run release --workspaces", false},
		{root, "pnpm --filter sub release", false},
		{root, "pnpm -r release", false},
		{root, "yarn workspace sub release", false},
	}
	if ladoHeavyScriptsToday(plan, root, "npm run release") || !ladoHeavyScriptsRefused(t, root, "npm run release") {
		t.Fatal("npm run release in a known folder is not judged by its content")
	}
	for _, tc := range cases {
		done := make(chan bool, 1)
		go func() { done <- ladoHeavyScriptsRefused(t, tc.cwd, tc.command) }()
		var got bool
		select {
		case got = <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s in %s: the hook did not end", tc.command, tc.cwd)
		}
		today := ladoHeavyScriptsToday(plan, tc.cwd, tc.command)
		if got != today || got != tc.heavy {
			t.Errorf("%s in %s: heavy = %v, today %v, want %v", tc.command, tc.cwd, got, today, tc.heavy)
		}
	}
}

func TestLadoHeavyScriptsFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no named pipes in the file system on Windows")
	}
	ladoHeavyGuardEnv(t, "npm run typecheck")
	dir := t.TempDir()
	if err := exec.Command("mkfifo", filepath.Join(dir, "package.json")).Run(); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan bool, 1)
	go func() { done <- ladoHeavyScriptsRefused(t, dir, "npm run typecheck") }()
	select {
	case got := <-done:
		if !got {
			t.Fatal("a named pipe package.json did not fall back to the plan")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the hook blocked on a named pipe package.json")
	}
}

func TestLadoHeavyScriptsDoNotRun(t *testing.T) {
	ladoHeavyGuardEnv(t)
	dir := t.TempDir()
	made := filepath.Join(dir, "made")
	substituted := filepath.Join(dir, "substituted")
	ladoHeavyScriptsTree(t, dir, map[string]map[string]string{".": {
		"typecheck": "touch " + made + " && echo $(touch " + substituted + ") && tsc",
		"premake":   "touch " + made,
		"make":      "electron-forge make",
	}})
	if ladoHeavyScriptsRefused(t, dir, "npm run typecheck") {
		t.Fatal("a script of touch and tsc is heavy")
	}
	if !ladoHeavyScriptsRefused(t, dir, "npm run make") {
		t.Fatal("electron-forge make is light")
	}
	for _, path := range []string{made, substituted} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("judging a script ran it: %s exists (%v)", path, err)
		}
	}
}
