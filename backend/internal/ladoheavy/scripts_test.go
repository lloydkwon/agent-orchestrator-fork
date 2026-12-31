package ladoheavy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLadoHeavyPackageScript(t *testing.T) {
	cases := []struct {
		cmd  string
		ok   bool
		want ScriptCall
	}{
		{"npm test", true, ScriptCall{Manager: "npm", Script: "test"}},
		{"npm t -- a.test.ts", true, ScriptCall{Manager: "npm", Script: "test", Args: []string{"a.test.ts"}}},
		{"npm run build", true, ScriptCall{Manager: "npm", Script: "build"}},
		{"npm run-script build", true, ScriptCall{Manager: "npm", Script: "build"}},
		{"npm run test a.test.ts --silent -- -t x", true, ScriptCall{Manager: "npm", Script: "test", Args: []string{"a.test.ts", "-t", "x"}}},
		{"npm --prefix frontend run typecheck", true, ScriptCall{Manager: "npm", Dir: "frontend", Script: "typecheck"}},
		{"npm run typecheck --prefix=frontend", true, ScriptCall{Manager: "npm", Dir: "frontend", Script: "typecheck"}},
		{"pnpm -C packages/ui build", true, ScriptCall{Manager: "pnpm", Dir: "packages/ui", Script: "build", ByName: true}},
		{"pnpm --dir=ui run build x", true, ScriptCall{Manager: "pnpm", Dir: "ui", Script: "build", Args: []string{"x"}}},
		{"pnpm run test -- a.test.ts", true, ScriptCall{Manager: "pnpm", Script: "test", Args: []string{"--", "a.test.ts"}}},
		{"yarn --cwd web test -- a.test.ts", true, ScriptCall{Manager: "yarn", Dir: "web", Script: "test", Args: []string{"a.test.ts"}}},
		{"yarn typecheck --pretty", true, ScriptCall{Manager: "yarn", Script: "typecheck", Args: []string{"--pretty"}, ByName: true}},
		{"bun run build", true, ScriptCall{Manager: "bun", Script: "build"}},
		{"FOO=1 /usr/bin/npm test", true, ScriptCall{Manager: "npm", Script: "test"}},
		{"npm --loglevel silent test", true, ScriptCall{Manager: "npm", Script: "test"}},
		{"npm -w web test", true, ScriptCall{Manager: "npm", Script: "test", Workspace: true}},
		{"npm test --workspaces", true, ScriptCall{Manager: "npm", Script: "test", Workspace: true}},
		{"pnpm --filter web build", true, ScriptCall{Manager: "pnpm", Script: "build", ByName: true, Workspace: true}},
		{"pnpm -r test", true, ScriptCall{Manager: "pnpm", Script: "test", Workspace: true}},
		{"pnpm -w test", true, ScriptCall{Manager: "pnpm", Script: "test", Workspace: true}},
		{"pnpm --workspace-root run build", true, ScriptCall{Manager: "pnpm", Script: "build", Workspace: true}},
		{"yarn workspace web build", true, ScriptCall{Manager: "yarn", Workspace: true}},
		{"bun test", false, ScriptCall{}},
		{"bun build ./a.ts", false, ScriptCall{}},
		{"npm install", false, ScriptCall{}},
		{"npm exec vitest", false, ScriptCall{}},
		{"pnpm dlx vitest", false, ScriptCall{}},
		{"pnpm vitest run", true, ScriptCall{Manager: "pnpm", Script: "vitest", Args: []string{"run"}, ByName: true}},
		{"npm run", false, ScriptCall{}},
		{"npm", false, ScriptCall{}},
		{"npx vitest", false, ScriptCall{}},
		{"tsc", false, ScriptCall{}},
	}
	for _, c := range cases {
		got, ok := PackageScript(strings.Fields(c.cmd))
		if ok != c.ok {
			t.Errorf("PackageScript(%q) ok = %v, want %v", c.cmd, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.Manager != c.want.Manager || got.Dir != c.want.Dir || got.Script != c.want.Script ||
			got.Workspace != c.want.Workspace || got.ByName != c.want.ByName || !slices.Equal(got.Args, c.want.Args) {
			t.Errorf("PackageScript(%q) = %+v, want %+v", c.cmd, got, c.want)
		}
	}
}

func TestLadoHeavyShellLine(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"npx", "-c", "tsc && vitest run"}, "tsc && vitest run"},
		{[]string{"npx", "--yes", "-p", "vitest", "--call", "vitest run"}, "vitest run"},
		{[]string{"/usr/bin/npx", "--call=vitest run"}, "vitest run"},
		{[]string{"npm", "exec", "-w", "web", "-c", "vitest run"}, "vitest run"},
		{[]string{"CI=1", "npm", "x", "-c", "vitest run"}, "vitest run"},
		{[]string{"pnpm", "exec", "-c", "tsc && vitest run"}, "tsc && vitest run"},
		{[]string{"pnpm", "-r", "exec", "--shell-mode", "vitest", "run", "|", "tail"}, "vitest run | tail"},
		{[]string{"npx", "vitest", "-c", "vitest.config.ts"}, ""},
		{[]string{"npm", "exec", "--", "vitest", "-c", "vitest.config.ts"}, ""},
		{[]string{"pnpm", "exec", "vitest", "-c", "vitest.config.ts"}, ""},
		{[]string{"npm", "run", "-c", "vitest run"}, ""},
		{[]string{"npx", "-c"}, ""},
		{nil, ""},
	} {
		got, ok := ShellLine(c.argv)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("ShellLine(%q) = %q, %v, want %q", c.argv, got, ok, c.want)
		}
	}
}

func TestLadoHeavyPackageScripts(t *testing.T) {
	dir := t.TempDir()
	writePackageJSON(t, dir, `{"name":"x","scripts":{"typecheck":"tsgo --noEmit","build":"npm run package"}}`)
	scripts, err := PackageScripts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if scripts["typecheck"] != "tsgo --noEmit" || scripts["build"] != "npm run package" {
		t.Fatalf("scripts = %v", scripts)
	}

	broken := t.TempDir()
	writePackageJSON(t, broken, `{"scripts":`)
	if _, err := PackageScripts(broken); err == nil {
		t.Fatal("broken JSON read without an error")
	}

	big := t.TempDir()
	writePackageJSON(t, big, `{"scripts":{"a":"`+strings.Repeat("x", MaxPackageJSON)+`"}}`)
	if _, err := PackageScripts(big); err == nil {
		t.Fatal("a package.json over the limit was read")
	}

	if _, err := PackageScripts(t.TempDir()); err == nil {
		t.Fatal("a missing package.json read without an error")
	}

	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "package.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := PackageScripts(folder); err == nil {
		t.Fatal("a folder named package.json was read")
	}
}

func TestLadoHeavyPackageScriptsFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no named pipes in the file system on Windows")
	}
	dir := t.TempDir()
	if err := exec.Command("mkfifo", filepath.Join(dir, "package.json")).Run(); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := PackageScripts(dir)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a named pipe was read as package.json")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a named pipe blocked")
	}
}

func TestLadoHeavyFindPackageDir(t *testing.T) {
	root := t.TempDir()
	writePackageJSON(t, root, `{}`)
	deep := filepath.Join(root, "src", "lib")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, ok := FindPackageDir(deep); !ok || got != root {
		t.Fatalf("FindPackageDir = %q, %v; want %q", got, ok, root)
	}
	if got, ok := FindPackageDir(root); !ok || got != root {
		t.Fatalf("FindPackageDir(root) = %q, %v", got, ok)
	}
}

func writePackageJSON(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
