# ao lado

LADO commands for a project in LADO mode. This page covers the three an
orchestrator uses with the developer: `ao lado todo`, `ao lado limits` and
`ao lado relay`, and the one an execution worker runs its heavy builds and
tests through: `ao lado heavy`. Run `ao lado --help` for the others (`plan`,
`knowledge`, `timings`).

## Syntax

```text
ao lado todo [--project <id>] [--json]
ao lado limits [--json]
ao lado limits release <account-key> --reason <text> [--json]
ao lado relay --task <task id or issue number> --message '<instruction>' --evidence-file - [--session <id>] [--outside-plan] [--json]
ao lado heavy -- <command> [args...]
```

---

### ao lado todo

Show what the project's LADO work needs from the developer now, what runs and
what merged in the last 24 hours. LADO computes it at call time with the same
rules as the AO desktop app's board, so run it before you tell the developer
that something waits, runs or merged, or that nothing is left for them to do.
Do not piece that state together from `gh`, a part of LADO's API, a worker's
report or memory.

```text
ao lado todo
ao lado todo --project agent-orchestrator-fork --json
```

- The project defaults to `AO_PROJECT_ID`, then the current session's
  project, then the registered repository of the working directory.
- The first line is the status line, the one LADO also puts at the end of
  each delivery of its notices (`LADO 현황(14:05): 계획 승인 대기 1 — 이슈 #46
  <제목> / 진행 중: 실행 중 1`). `사람 할 일 없음` means nothing waits for the
  developer. A long line is cut at 600 characters and ends with
  `… (전체: ao lado todo)`.
- Then a table per list: «사람이 할 일» with the app action for each item,
  «진행 중», and «24시간 안에 완료», with the issue (`이슈 #N`), the pull
  requests (`PR #N`, `MR !N`), the reason and since when; the last line counts
  the board's lanes («세션 카드» counts every task whose worker started,
  finished ones too, so it can be more than the cards the board shows).
- The developer's items: a plan to approve, an approval to give again (an
  edited issue needs a new plan), a plan with problems or a failed plan
  request, an integration to approve (marked `CI 결과 없음` when the head has
  no CI result), a PR approved only or whose merge LADO stopped (the Merge
  button), a worker waiting for an answer, a relay waiting for the developer's
  Send, a conflict LADO's resolve workers gave up on, and blocked or failed
  tasks. A plan worker's question is not listed: its session is not a run.
  Work in progress: plans being written, plans whose worker has not started
  (`계획 워커 시작 전`, with the reason when it waits for a slot), queued and
  starting runs, runs (with their parts), verification and integration.
- An archived project says so with no lists; a project with LADO mode off says
  so and still lists what LADO's tasks wait for.
- `--json` prints the daemon's answer to
  `GET /api/v1/lado/projects/{projectId}/attention`: `computedAt`, `archived`,
  `ladoMode`, `human`, `inProgress`, `recent`, `lanes` and `statusLine`; each
  item has `kind`, `label`, `issue`, `prs`, `state`, `reason`, `reasonText`,
  `since`, `action` and `actionText`.

---

### ao lado limits

List the account usage limits LADO recorded, held or released.

While an account is at its usage limit, LADO holds every new worker on that
account until the reset time: plan workers and queued runs wait as
`account_limited`. LADO releases a limit by itself at its reset, when a worker
stopped at the limit completes its next turn, and when it sees the account
logged in to another login (it records only a hash of the login, never the
email). The table shows each account key (such as `claude:device-claude`, the
computer's own Claude login), whether the limit is `active`, `released` or
`expired`, its reset time, and why and when it was released.

### ao lado limits release

Release an active limit by hand, such as after the developer logged in to
another account and LADO did not notice.

```text
ao lado limits release claude:device-claude --reason "the developer logged in to another account"
```

- `<account-key>` is a key from `ao lado limits`.
- `--reason` is required, 1 to 500 characters; LADO keeps it in its audit log.
  Without it, or without the key, the command exits 2.
- LADO checks the `account_limited` waits again, so they start on the
  dispatcher's next pass, and resumes the workers the limit stopped within a
  minute.
- An unknown key is `LADO_ACCOUNT_LIMIT_NOT_FOUND`; a limit already released or
  past its reset is `LADO_ACCOUNT_LIMIT_NOT_ACTIVE`.

Never edit LADO's database to release a limit.

---

### ao lado relay

Have LADO relay the developer's instruction to a running worker of a task, as
a LADO project's orchestrator. `ao send` to a LADO worker is refused; this is
the only way to instruct one.

```text
ao lado relay --task 49 --message '<the instruction>' --evidence-file - <<'LADO_EVIDENCE'
<the developer sentence, exactly as typed>
LADO_EVIDENCE
```

- The evidence is the developer's sentence to you, word for word, from the
  last 24 hours. Keep the heredoc delimiter quoted so the shell changes
  nothing in it.
- `--task` is the task id or the issue number (`49`, or `'#49'` quoted).
- `--session` picks the worker when several of the task's workers run.
- `--outside-plan` marks an instruction that adds a step or a path the
  approved plan does not have.
- `AO_SESSION_ID` names you. When LADO refuses, tell the developer its reason
  as it gave it.
- A Chat orchestrator's relay is checked against its conversation and
  delivered at once. A terminal orchestrator's relay waits for the
  developer's confirmation: the command ends with 0 and prints the relay id
  with `AO 앱(또는 폰)에서 확인을 기다림 — 개발자가 보내기를 눌러야 전달됩니다`.
  Nothing reaches the worker until the developer presses Send in the AO app
  or on the phone. Tell the developer `AO 앱(또는 폰)에서 보내기를 눌러 주세요`,
  do not confirm it for them, and do not run the same relay again; a LADO
  notice says whether it was delivered, rejected, expired (30 minutes) or
  failed.

---

### ao lado heavy

Run one heavy build or test of a LADO execution worker in a turn shared by
every LADO worker on this computer. At most the number set in Settings › Runs
run at once; the rest wait in line, first come first served.

```text
cd app && ao lado heavy -- ./gradlew build
ao lado heavy -- sh -c 'cd app && ./gradlew build'
ao lado heavy -- timeout 600 go test ./...
```

- Put it right before the heavy command only. The shell ends the wrapper at
  `&&`, `;` or `|`, so `ao lado heavy -- cd app && ./gradlew build` runs the
  build outside the turn. To run a whole script in one turn, wrap `sh -c '…'`.
- A time limit goes inside the wrapper, as in the last form. Outside it, the
  wait for a turn counts in the limit.
- Heavy: a whole build, a whole test run (`go test ./...`, `npm test`,
  `./gradlew build`, also a `vitest run --shard=1/4`), and the approved plan's
  test commands. A run narrowed to one package, file or test
  (`go test ./internal/cli/`, `npx vitest run src/a.test.ts`,
  `./gradlew test --tests X`) needs no turn: run it as it is.
- In Claude Code, run it with `run_in_background: true` and
  `timeout: 7200000`, then read its output when it ends. The wait counts in
  the timeout, and a background command without one stops after 30 minutes.
  This needs `BASH_MAX_TIMEOUT_MS` of 7200000 or more in Claude Code's
  settings; Claude Code cuts a longer timeout down to that limit.
- A Claude Code execution worker's command hook refuses a heavy command
  outside a turn, and a wrapped one without that background and timeout. The
  refusal gives the form to use.
- The command's input, output, signals and exit code pass through. While it
  waits, stderr shows its place in line, what runs ahead of it and for how
  long. Exit code 127 means the program was not found, 126 that it could not
  start.
- It never stops a command. With turns off in Settings › Runs it runs the
  command at once; when the turn's folder (`<data dir>/lado/heavy`) is broken
  it says so in `errors.log` there, or on stderr, and runs the command without
  a turn. A command inside a turn does not wait for a second one.
- A worker that dies while it waits or runs frees its place by itself.
- It takes no `--json`, and it does not need the daemon.
