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
		{"./gradlew test integrationTest --tests X", true},
		{"./gradlew :core:test --tests A :api:test --tests B", false},
		{"./gradlew :app:assembleDebug", true},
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
		{"npm test -- --testTimeout 30000", true},
		{"npm test -- --shard 1/4", true},
		{"npm run test --loglevel silent", true},
		{"npm --loglevel silent test", true},
		{"yarn test --testTimeout 30000", true},
		{"npm test -- --testTimeout 30000 src/a.test.ts", false},
		{"npm run test src/a.test.ts", false},
		{"npm run lint -- --fix src/a.ts", false},
		{"npm -w web test -- --update src/a.test.ts", true},
		{"npm -w web test -- --hide-skipped-tests src/a.test.ts", true},
		{"npm -w web test -- --coverageReporters text lcov", true},
		{"pnpm --filter web test src/a.test.ts", false},
		{"pnpm --filter web test -- src/a.test.ts", true},
		{"pnpm -r test -- --coverage", true},
		{"pnpm -r test -- --testTimeout 30000", true},
		{"pnpm build -- --mode=production", true},
		{"yarn test --coverage -- --verbose", true},
		{"npm run -- test", true},
		{"pnpm -w test", true},
		{"pnpm -w test src/a.test.ts", false},
		{"pnpm run --workspace-root build", true},
		{"npm -w web test", true},
		{"pnpm vite build", true},
		{"pnpm vite dev", false},
		{"yarn run vitest run", true},
		{"yarn run vitest run src/a.test.ts", false},
		{"yarn --cwd vite vite build", true},
		{"bun --bun next build", true},
		{"npm run vite build", false},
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
		{"npx vitest bench", true},
		{"npx playwright test e2e/login.spec.ts", false},
		{"npx playwright test -g login", false},
		{"npx playwright install", false},
		{"npx jest src/a.test.ts", false},
		// An option's value is not a file that narrows the run.
		{"npx vitest run --shard=1/4 --bail 1", true},
		{"npx vitest run --testTimeout 30000 --hookTimeout 30000 --retry 2", true},
		{"npx vitest run --max-workers 2", true},
		{"npx vitest run --exclude e2e/** --coverage.reporter text", true},
		{"npx vitest run --coverage", true},
		{"npx vitest run --coverage src/a.test.ts", false},
		{"npx vitest run --coverage.enabled --sequence.shuffle --browser.headless src/a.test.ts", false},
		{"npx vitest run --coverage.provider v8 --coverage.reports-directory out --sequence.seed 7", true},
		{"npx vitest run --update src/a.test.ts", true},
		{"npx vitest run --reporter junit --outputFile.junit junit.xml", true},
		{"npx vitest run --outputFile.junit=junit.xml src/a.test.ts", false},
		{"npx vitest run --poolOptions.forks.maxForks 2", true},
		{"npx vitest run --isolate false", true},
		{"npx vitest run -w false", true},
		{"npx vitest run --isolate false src/a.test.ts", false},
		{"npx vitest run --pass-with-no-tests src/a.test.ts", true},
		{"npx vitest run --passWithNoTests src/a.test.ts", false},
		{"npx vitest run --silent --bail 1", true},
		{"npx vitest run --no-file-parallelism src/a.test.ts", false},
		{"npx vitest run -- src/a.test.ts", true},
		{"npx vitest run --bail 1 src/a.test.ts", false},
		{"npx vitest run --coverage.reporter=text --max-workers=2 src/a.test.ts", false},
		{"npx vitest run --test-name-pattern login", false},
		{"npx vitest run --run src/a.test.ts", false},
		{"npx vitest run --color src/a.test.ts", false},
		{"npx jest --testPathIgnorePatterns e2e slow", true},
		{"npx jest --maxWorkers 2 --testTimeout 30000", true},
		{"npx jest --moduleDirectories lib vendor --notifyMode always", true},
		{"npx jest --bail src/a.test.ts", false},
		{"npx jest --coverage src/a.test.ts", false},
		{"npx jest --watchman false", true},
		{"npx jest --selectProjects=web src/a.test.ts", true},
		{"npx jest --collectCoverageFrom=src/a.ts src/a.test.ts", false},
		{"npx jest -- src/a.test.ts", false},
		{"npx mocha -t 5000", true},
		{"npx mocha --bail test/a.spec.js", false},
		{"npx mocha --global login --timeouts 5000", true},
		{"npx mocha --spec test/a.spec.js", false},
		{"npx playwright test --max-failures 1 --repeat-each 3", true},
		{"npx playwright test --project chromium firefox", true},
		{"npx playwright test e2e/login.spec.ts --project chromium firefox", false},
		{"npx playwright test --test-list smoke.txt", false},
		{"npx playwright test -u changed", true},
		{"npx playwright test -u --retries 1", true},
		{"npx -w frontend vitest run", true},
		{"bun test", true},
		{"bun test --timeout 5000", true},
		{"bun test --retry 2 --shard 1/3 --require ./setup.ts", true},
		{"bun test --bail src/a.test.ts", false},
		{"bun test src/a.test.ts", false},
		// npm exec, yarn and pnpm 7 to 9 drop the "--".
		{"npm exec jest -- --coverage", true},
		{"npm exec jest -- --testTimeout 30000 src/a.test.ts", false},
		{"yarn mocha -- --timeout 5000", true},
		{"npm exec playwright test -- --headed", true},
		{"npm exec vite -- build", true},
		{"pytest -- --cov src", true},
		{"cargo test -- --features net", true},
		{"go build -- ./...", true},
		{"go build -- ./cmd/ao", false},
		{"./gradlew --console plain -- test", true},
		{"./gradlew -- test --tests FooTest", false},
		{"mvn -- verify", true},
		{"bazel test -- //... -//slow/...", true},
		// Another program starts the tool.
		{"npx cross-env NODE_ENV=test vitest run", true},
		{"uv run --with pytest-cov pytest --cov src", true},
		{"uv run pytest tests/test_a.py", false},
		{"/usr/bin/time -v go test ./...", true},
		{"taskset -c 0-3 go test ./...", true},
		{"taskset 3 go test ./...", true},
		{"taskset -c 0-3 go test ./internal/cli/", false},
		{"node --experimental-vm-modules node_modules/jest/bin/jest.js", true},
		{"node --run test", true},
		{"npx run-s typecheck test", true},
		// The tool's own options come before its command.
		{"go -C backend test ./...", true},
		{"go -C backend test ./internal/cli/", false},
		{"cargo +nightly --locked test", true},
		{"cargo +nightly test parse", false},
		{"bazel --output_base /tmp/x test //...", true},
		{"python3 -X dev -Im pytest", true},
		{"python3.12 -m pytest tests/test_a.py", false},
		{"npx vite --config vite.build.ts build", true},
		{"npx vite --mode build preview", false},
		{"pnpm -r --workspace-concurrency 4 test", true},
		{"yarn workspace web test", true},
		{"yarn workspace web test src/a.test.ts", false},
		{"yarn workspaces foreach -A run build", true},
		// The whole folder narrows nothing.
		{"npx vitest run .", true},
		{"pytest ./", true},
		{"npx mocha test/**/*.spec.js", true},
		{"go test .", false},
		// Others
		{"pytest", true},
		{"python -m pytest", true},
		{"pytest tests/test_a.py", false},
		{"pytest -k login", false},
		{"pytest --cov src", true},
		{"pytest --ignore tests/e2e --durations 10 -W error", true},
		{"pytest --capture no --verbosity 2 --ds app.settings", true},
		{"pytest --cov src tests/test_a.py", false},
		{"pytest --cov-branch tests/test_a.py", false},
		{"pytest --cov --durations 10", true},
		{"pytest -- tests/test_a.py", false},
		{"pytest --version", false},
		{"pytest -h", false},
		{"pytest -v", true},
		{"cargo test", true},
		{"cargo build --release", true},
		{"cargo test -p core", false},
		{"cargo test parse", false},
		{"cargo test -- parse", false},
		{"cargo test -- --test-threads 1", true},
		{"cargo test -- --skip slow", true},
		{"cargo test --message-format short", true},
		{"cargo clippy --all-targets -- -D warnings", true},
		{"cargo clippy -p core -- -D warnings", false},
		{"cargo build --help", false},
		{"cargo test -v", true},
		{"mvn clean install", true},
		{"./mvnw verify", true},
		{"mvn -Dtest=FooTest test", false},
		{"mvn -Dtest=FooTest verify", true},
		{"mvn -Dit.test=FooIT verify", true},
		{"mvn -Dtest=FooTest -DskipITs verify", false},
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

// A rule that only guesses must not say light: the plan would not be asked.
func TestLadoHeavyAsksThePlanAboutGuesses(t *testing.T) {
	for cmd, asked := range map[string]bool{
		"poetry run test":                         true,
		"pipenv run test":                         true,
		"uv run test":                             true,
		"./gradlew lint":                          true,
		"./gradlew lint test --tests X":           true,
		"mvn spotless:check":                      true,
		"mvn spotless:check test -Dtest=FooTest":  true,
		"npm run build production":                true,
		"pnpm --filter web test src/a.test.ts":    true,
		"bazel test --target_pattern_file=all":    true,
		"npx --yes -c lint-all":                   true,
		"./gradlew --no-daemon":                   true,
		"mvn -q":                                  true,
		"pnpm --filter e2e playwright":            true,
		"uv run pytest tests/test_a.py":           false,
		"./gradlew clean test --tests X":          false,
		"mvn clean test -Dtest=FooTest":           false,
		"mvn -pl web verify":                      false,
		"yarn run vitest run src/a.test.ts":       false,
		"pnpm exec playwright test a.spec.ts":     false,
		"env CI=1 test -f go.mod":                 false,
		"bazel test //pkg:target":                 false,
		"npx cross-env CI=1 vitest run a.test.ts": false,
	} {
		words := strings.Fields(cmd)
		if got := Heavy(words, [][]string{words}); got != asked {
			t.Errorf("Heavy(%q) with the plan naming it = %v, want %v", cmd, got, asked)
		}
		if Heavy(words, nil) {
			t.Errorf("Heavy(%q) without a plan = true", cmd)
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
