# LADO 18. Heavy builds and tests of LADO's execution workers take computer-wide turns held by OS file locks

Date: 2026-12-31
Status: Accepted. Decided in issue #118 of this fork, whose plan the developer approved. Design in TDD §5.13, with §1.2, §4.2, §4.5, §5.3, §5.7, §10 and §13.

This fork took it from the LJY981008 fork, where it is ADR 0032: its issue #257 (PR 266, commit `25105b1cc8f301e7b43e5542bd661ef74ca0e85a`), its #264 (PR 273, commit `4ec8e43bab68d7ed3ab9b1e040da6e0a28454507`) and its #275 (PR 281, commit `1b20a2e8aa83b13ffbdebe20ab145891049791a1`). Only the turns came over. "In this fork" below says what differs and what stayed behind.

## Context

LADO runs several workers on one computer. Each one runs `go test ./...`, `npx vitest run` or `./gradlew build`, and each of those tools sizes its parallelism from the cores it sees. Two or three of them at once slow every run down and fill the memory. On 2026-12-24 one worker ran four vitest shards side by side; they reached 64 processes and 23.6 GB, passed the memory limit of the group LADO runs in, and took the app and the daemon down with them.

The dispatcher's concurrency caps count workers, not what a worker starts, and its memory hold only keeps new workers from starting.

## Decision

- **Heavy runs take turns across the computer.** The dispatch setting `maxHeavyRuns` is `-1` (automatic), `0` (off) or `1` to `8`. Automatic is the core count divided by 10, kept within 1 to 4: 1 on 16 cores, 2 on 20. The default is automatic.
- **What is heavy.** A full build, a full test run, a container or integration test that no filter narrows, and a command of the plan's `test_commands` that no rule knows. A run narrowed to one package, file or test is light, also when the plan lists it. `ladoheavy.Heavy` holds one rule per known tool. A rule says light only when it knows the run is narrow; when it can only guess, as with a Gradle task it does not know, the plan decides. A `package.json` script is judged by the commands it runs; when that decides nothing, its name and the plan decide.
- **The worker wraps the command.** `ao lado heavy -- <command>` waits for a turn, runs the command with its input, output, signals and exit code passed through, and gives the turn back when the command ends.
- **The turns are OS file locks, not daemon state.** `<data>/lado/heavy/` holds the policy, one lock file per turn, one ticket per waiter, the wait records and an error log. A holder that dies in any way releases its lock with it, and a daemon restart changes nothing. `datadirlock` already works this way on the three OSes. The files name a command by at most its first three words and never by an option or a value, because an argument may be a secret.
- **The hook refuses, it does not wait.** A Claude Code hook has 30 seconds and holds no process that could keep a turn. So the execution worker's command hook refuses a heavy command that is not wrapped and names the form to use. It also refuses a wrapped command without both `run_in_background: true` and a `timeout` of 7200000 (two hours) or more, because the wait counts in that time.
- **It fails open.** When the turn folder or a lock fails, the command runs without a turn and the failure goes to `errors.log` or stderr. The hook lets through a shell line it cannot read, a policy it cannot read and everything while turns are off. A turn must never stop a worker's work.
- **The other guards see the inner command.** The push guard strips `ao lado heavy --` like any other prefix. The read-only guard of plan workers allows only listed commands, so it refuses the wrapper.
- **The wait is not the worker's fault.** The run's deadline moves by the time the worker waited. The watch leaves the wait out of the stall time and out of the background limit.
- **Off means as before.** With 0 the wrapper runs its command at once, the hook lets heavy commands through, and the prompt carries no section on builds and tests.

## Why no exception for writes outside `~/.ao`

Everything the turns need is under `<data>/lado/heavy/`.

## In this fork

### What differs from the LJY981008 fork

1. A test runner's `--shard` alone (`vitest`, `jest`, `mocha`, `playwright`) does not narrow a run, so each shard takes a turn. There a shard is light, which would let the 2026-12-24 case through.
2. With turns off the whole prompt section is gone. There the general lines about narrow tests stay.
3. A wrapped command without a `timeout` is refused. There it passes. Claude Code stops a background command without one after 30 minutes, and the worker would then go to the end of the line.
4. The watch subtracts only the time a worker waited (`Board.WaitedSince`). There a worker that waits for or holds a turn is never stalled (`Board.Active`). This fork's watch also alerts when background work runs past its limit, and a run that hangs while it holds a turn stops every other worker, so that alert must stay.
5. The plan's `test_commands` come from the pinned plan (`PlanDirResolver.Revision` and `Service.RevisionTestCommands`), not from the copy in the run folder, which a worker can write. The LJY981008 fork reads them through `ladotask.RunPlans`, which this fork does not have. The wiring is in `wireLadoWork` and the watch wiring, so `daemon/daemon.go` has no line for it.
6. A Codex worker gets no mark. There it does, although its hooks cannot use it.
7. Nothing about a CPU cap: no setting, no mark, no line in the prompt.

Two more differences came out of the port. A word that an option takes as its value no longer reads as a file that narrows the run: there `vitest run --shard=1/4 --bail 1`, `pytest --cov src` and `cargo clippy -- -D warnings` are light and run without a turn. The options of each runner are listed in `ladoheavy/runners.go`. And a shell loop in the plan's `test_commands` no longer makes every loop heavy. The shell reader gives `done` as a command of its own, so with `for …; done` in the plan every line that ended in `done` was refused (`ladoShellControlWords` in `cli/lado_heavy_guard.go`).

### What stayed behind

| Left out | Why |
|---|---|
| The worker CPU cap (`worker_cpu_limit`, `AO_LADO_CPU_LIMIT`, `GOMAXPROCS`, `GRADLE_OPTS`) | It rides on `ladopriority`, which this fork does not have. The issue's acceptance criteria are all about the turns. It can follow on its own |
| The worker priority (`ladopriority`, PR 259) and the routine allow list (`ladoroutine`, PR 215) | Features of their own, not asked for |
| Each worker's own Gradle daemon and its cleanup (PR 273) | It serves the CPU cap |
| The issue and automation guards that read the inner command | This fork does not have them |
| `Board.Active` and the watch's `heavySeen` | See 4 above |

### What was measured

There, on 20 cores with four jobs at once (two `go build -a ./...`, two `npx vitest run`), three rounds each with everything off and with a CPU cap of 2 **and** 2 turns: runnable processes fell to 29 %, CPU pressure to 28 %, and the time until all four ended grew to 1.40 times. The cap and the turns were on together, so those numbers are not the turns' alone. On a 16-core computer automatic is 1, so several workers that run full suites at the same time may take longer still. The setting raises it.

Here, with `ao lado heavy -- sleep 3` started twice at once in a data folder of its own: 6.03 s with one turn, with the later one printing its place on stderr, and 3.03 s with turns off and nothing on stderr. `ao lado heavy -- sh -c 'exit 7'` exits with 7.

## Consequences

- **It is on after the upgrade.** It holds for the Claude Code execution workers of every project in LADO mode, projects that use Gradle included. Settings › Runs turns it off, and the change reaches waiting commands in about a minute.
- **A worker that was running gets it when it resumes.** The mark goes on every start: a new one, a restore, a Chat resume and an agent switch. Such a worker's prompt has no section on turns. Its first heavy command is refused, and that one refusal names the wrapper, `run_in_background: true` and `timeout: 7200000`.
- **It needs `BASH_MAX_TIMEOUT_MS` of 7200000 or more** in Claude Code's settings. Claude Code 2.1.358 does not refuse a longer `timeout`; it cuts it to that limit, and says so in the result of a background command. A lower limit therefore ends a long wait early, and the worker lines up again. Whether the hook sees the value before or after the cut was not measured. The refusal that is about the timeout names the variable. Without a `timeout` a background command ends after 1800000 ms.
- **Some heavy runs stay outside the turns** and may overlap with a worker's turn:
  - the check commands LADO's verification runs in the daemon (`service/ladoverify/runner.go`),
  - the build of an automatic update of the installed app,
  - sessions that are not LADO execution workers,
  - Codex workers, which only read about the turns in their prompt.
- **A run that hangs in its turn holds everyone up.** A turn has no time limit. The prompt asks for the limit inside the turn, the watch alerts once background work passes three times the stall time, and the run's deadline ends the worker while it has no PR, which frees the turn.
- **A wrapper that is killed outright may leave processes behind.** Its turn is freed all the same. Linux ends only the wrapper's direct child, macOS ends nothing, and Windows ends the whole tree through a job object.
- **A worker in the permission mode default or accept-edits may be asked for each wrapped command**, because a rule that allows `./gradlew …` does not match `ao lado heavy -- ./gradlew …`. Allowing `ao lado heavy` as a whole would allow any command, so do not do that.
- **An option the rules do not list still reads as a filter** when its value is a word of its own, so a new option of jest, mocha, playwright, bun, pytest or cargo can let a whole run through. `--option=value` never does. For vitest it is the other way round: a new switch before a file makes a narrow run wait for a turn.
- **A tool or a launcher no rule knows runs at once** unless the plan's `test_commands` hold the same words: turbo, nx, make, tox, `cargo nextest`, `mise exec` and others.
- **A folder narrows a run however much it holds.** The rules do not look at the disk, so `pytest tests` and `vitest run src` count as narrow, in a script's own line too. `.` and a `**` pattern do not.
- **A script judged by its name waits more often than it must.** Its runner is unknown, so a file counts only when every runner would read it as one: `pnpm --filter web test -- a.test.ts` waits, `pnpm --filter web test a.test.ts` only when the plan lists it.
- **Light commands of the plan wait too.** A `test_commands` entry that no rule knows, such as `npm run api`, takes a turn even when it is quick.
- **Two readers keep the original deadline.** The API's `deadlineAt` shows it, and the restore after a reboot (`daemon/lado_startup_restore_wiring.go`) does not bring back a run past it, even when the wait moved its deadline.
- **The waiting-for-an-answer alert does not know the turns** (`ladowatch/awaiting.go`). It matters only for a worker whose background work LADO cannot read.
- **Data folders are separate computers.** A daemon with a data folder of its own counts its own turns.
- **Windows and macOS are not measured.** `go vet` checks that the package builds for them.
- **The wiring can be lost silently.** Without the field in `session_manager/manager.go`, the build fails; without the calls in `lado_wiring.go` or `lado_watch_wiring.go` it passes and workers run without turns. `daemon/lado_heavy_wiring_test.go` fails for each of them.

## Alternatives

- **Wait inside the hook.** The hook's 30 seconds, and no process to hold the turn.
- **Turns held by the daemon.** A daemon restart or crash would lose or strand them. The OS releases a file lock with its holder.
- **A `PATH` shim for the build tools.** It misses `./gradlew` and every command called by its path.
- **A memory term in the automatic number.** On the owner's computer (16 cores, 62 GB) it gives the same 1, and the case of 2026-12-24 passed a group's limit, not the computer's memory.
- **A cherry-pick of the three commits.** PR 266 is one commit over 104 files that mixes the turns with the CPU cap, the priority and the allow list. Taking the new files from the last of the three commits and adding the lines in existing files by hand left less to undo.
