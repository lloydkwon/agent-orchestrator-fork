package ladoheavy

import (
	"strings"
	"testing"
)

func TestLadoHeavy(t *testing.T) {
	plan := [][]string{
		{"cd", "backend"},
		{"go", "test", "./internal/domain/"},
		{"npm", "run", "lint"},
		{"npm", "run", "frontend:typecheck"},
		{"make", "e2e"},
		{"git", "diff", "--check"},
		{"npx", "vitest", "run", "src/a.test.ts"},
		{"tsc", "--noEmit"},
		{"node", "--test"},
		{"node", "scripts/gen.mjs"},
	}
	cases := []struct {
		cmd  string
		want bool
	}{
		// Gradle
		{"./gradlew clean build", true},
		{"./gradlew containerTest", true},
		{"./gradlew test", true},
		{"./gradlew containerTest build --tests X", true},
		{"./gradlew containerTest test --tests X", true},
		{"./gradlew --tests X containerTest", true},
		{"./gradlew :app:integrationTest", true},
		{"./gradlew -I init.gradle --no-daemon check", true},
		{"gradlew.bat assemble", true},
		{"./gradlew test --tests X", false},
		{"./gradlew :app:integrationTest --tests X", false},
		{"./gradlew containerTest --tests X", false},
		{"./gradlew containerTest --tests=X", false},
		{"./gradlew containerTest --tests X integrationTest --tests Y", false},
		{"./gradlew containerTest --tests X integrationTest", true},
		{"./gradlew test --tests=X", false},
		{"./gradlew clean", false},
		{"./gradlew --stop", false},
		{"./gradlew -p sub dependencies", false},
		// Go
		{"go test ./...", true},
		{"go build -a ./...", true},
		{"go vet ./...", true},
		{"GOFLAGS=-p=2 go test -race ./...", true},
		{"go test all", true},
		{"go test ./internal/domain", false},
		{"go test ./internal/domain/", false},
		{"go test -coverpkg ./... ./internal/domain", false},
		{"go test -run Lado ./internal/cli/ ./internal/daemon/", false},
		{"go build ./cmd/ao", false},
		{"go mod tidy", false},
		{"go run ./cmd/x ./...", false},
		// npm and friends
		{"npm test", true},
		{"npm run test", true},
		{"npm run build", true},
		{"npm run test:e2e", true},
		{"pnpm test", true},
		{"yarn build", true},
		{"npm test -- --run", true},
		{"npm test -- src/a.test.ts", false},
		{"npm run test src/a.test.ts", false},
		{"npm install", false},
		{"npm run dev", false},
		// Runners
		{"npx vitest run", true},
		{"npx vitest", true},
		{"npx --yes vitest run --reporter dot", true},
		{"pnpm exec vitest run", true},
		{"pnpm vitest run", true},
		{"npx playwright test", true},
		{"npx playwright test --project chromium", true},
		{"npx jest", true},
		{"npx vitest run src/renderer/lib/lado.test.ts", false},
		{"vitest run --shard=1/4", true},
		{"npx vitest run --shard 2/4", true},
		{"vitest run src/a.test.ts --shard=1/2", false},
		{"npx vitest run -t 'some name'", false},
		{"npx vitest related src/a.ts", false},
		{"npx playwright test e2e/login.spec.ts", false},
		{"npx playwright test -g login", false},
		{"npx playwright install", false},
		{"npx jest src/a.test.ts", false},
		// Others
		{"pytest", true},
		{"python -m pytest", true},
		{"pytest tests/test_a.py", false},
		{"pytest -k login", false},
		{"cargo test", true},
		{"cargo build --release", true},
		{"cargo test -p core", false},
		{"cargo test parse", false},
		{"mvn clean install", true},
		{"./mvnw verify", true},
		{"mvn -Dtest=FooTest test", false},
		{"mvn dependency:tree", false},
		{"dotnet test", true},
		{"dotnet test --filter Name~Foo", false},
		{"bazel test //...", true},
		{"bazel test //pkg:target", false},
		// Type checkers, node's runner, bundlers and packagers
		{"tsc --noEmit", false},
		{"tsgo -p tsconfig.json", false},
		{"node --test", false},
		{"node --test src/a.test.mjs", false},
		{"node scripts/gen.mjs", true},
		{"node scripts/other.mjs", false},
		{"vite build --config vite.build.config.ts", true},
		{"npx vite build", true},
		{"vite", false},
		{"next build", true},
		{"next dev", false},
		{"electron-forge package", true},
		{"electron-forge make", true},
		{"electron-forge publish", true},
		{"electron-forge start", false},
		{"webpack --mode production", true},
		{"webpack serve", false},
		{"webpack --watch", false},
		{"electron-builder --linux", true},
		{"npx tsgo --noEmit", false},
		// The plan's test_commands decide what no rule knows.
		{"npm run lint", true},
		{"npm run frontend:typecheck", true},
		{"make e2e", true},
		{"make e2e FAST=1", false},
		{"make build", false},
		// ... but a known narrow run stays light, and look-around commands
		// never wait.
		{"npx vitest run src/a.test.ts", false},
		{"cd backend", false},
		{"git diff --check", false},
		{"grep -r foo .", false},
		{"", false},
		{"FOO=1", false},
	}
	for _, c := range cases {
		if got := Heavy(strings.Fields(strings.ReplaceAll(c.cmd, "'", "")), plan); got != c.want {
			t.Errorf("Heavy(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

func TestLadoHeavyJudge(t *testing.T) {
	cases := []struct {
		cmd  string
		want Verdict
	}{
		{"tsgo --noEmit", VerdictLight},
		{"cd frontend", VerdictLight},
		{"FOO=1 tsc", VerdictLight},
		{"", VerdictLight},
		{"electron-forge make", VerdictHeavy},
		{"vitest run --config vite.renderer.config.ts", VerdictHeavy},
		{"vitest run --config vite.renderer.config.ts a.test.ts", VerdictLight},
		{"eslint .", VerdictUnknown},
		{"node ./scripts/build-daemon.mjs", VerdictUnknown},
		{"turbo run build", VerdictUnknown},
		{"make", VerdictUnknown},
	}
	for _, c := range cases {
		if got := Judge(strings.Fields(c.cmd)); got != c.want {
			t.Errorf("Judge(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

func TestLadoHeavyIgnoresPlanWithoutCommands(t *testing.T) {
	if Heavy([]string{"make", "e2e"}, nil) {
		t.Fatal("an unknown command is heavy without a plan")
	}
	if !Heavy([]string{`C:\repo\gradlew.bat`, "build"}, nil) {
		t.Fatal("a Windows path to gradlew.bat is not read as gradlew")
	}
	if !Heavy([]string{"/usr/bin/make", "e2e"}, [][]string{{"make", "e2e"}}) {
		t.Fatal("a program given by path does not match the plan's bare name")
	}
}
