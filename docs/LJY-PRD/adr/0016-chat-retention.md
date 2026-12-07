# LADO 16. Raw provider events and old activity output are kept for a period, not forever

Date: 2026-12-01
Status: Accepted. Decided in issue #110 of the LJY981008 fork, plan revision 1, approved 2026-12-01; brought into this fork by agent-orchestrator-fork#93 (`git cherry-pick -x` of `a9d71ede2`, numbered 0016 here because 0014 and 0015 were taken). Design in TDD §5.9.

## Context

A chat's history only grows. `/clear` empties the agent's context, not the database. On 2026-12-01 the owner's database was 11.6 GB: `conversation_provider_events` 8.2 GB (and 0.7 GB of indexes), `conversation_activities` 2.3 GB, `conversation_messages` 0.17 GB. The provider events grew by about 1.4 GB a week.

Upstream's migration `0066_chat_session_mode.sql` calls the provider events append-only: when a projection turns out to be wrong, they are the one way to know what the provider really said.

Facts checked before deciding:

- The product reads the provider events in two places only. `InsertConversationProviderEvent` drops an event whose `(conversation_id, provider_event_id)` is there already, and its projection with it; it reads no payload. `SelectVerifiedAuthenticationTurn` reads the payload of the active branch's `turn.completed` events. Nothing rebuilds a projection or exports from them.
- A live reconnect's replay comes from the persistent host's prompt journal, not from this table. Its ids are `acp-host:<token>:<n>`, and the journal is emptied when AO acknowledged the prompt's result or sent the next prompt. So only the turn last sent to the provider can come again.
- A cold reconnect imports the provider's whole history again, with the same ids every time (`acp-history:<digest>`, `codex-history:…`).
- `command_output` and `streamed_text` are read by `activityDetailPayload` only. `streamed_text` means something else for each kind: a command's keystrokes, a tool's progress, a file change's patch output, but also a reasoning text and, with `detail.nestedAgent`, a nested agent's answer, which exist nowhere else. `detail_json` is read by the history import's fingerprint and by LADO's timings.
- The database has `auto_vacuum` NONE: deleted rows leave free pages that new rows use, and the file does not shrink. A `VACUUM` in a running daemon holds the only writer for minutes.

## Decision

- **What append-only means now.** Within the retention period AO keeps every word of the provider. After it, AO keeps the turn boundaries and the ids that can come again. The upstream comment stays as it is, so upstream merges without a conflict.
- **A boundary per conversation.** The earliest of: now less the period; when the earliest queued or running turn was requested; when the turn last sent to the provider was requested (not queued or cancelled, with a provider turn id). Rows at the boundary or newer stay. The same rule holds for every branch, active or not, and for ended sessions, which can be restored.
- **Provider events.** `turn.started` and `turn.completed` stay whole. An event without an id, or with an `acp-host:` id, is deleted. Any other keeps its row, so that its id still drops a repeated import, with the payload `{}`.
- **Activity output.** Of finished activities, `command_output` is emptied for every kind, and `streamed_text` for `command`, `file_change` and a `mcp_tool` without `nestedAgent`. Reasoning, nested agents' answers, the summaries, the details, the revision and the times stay. The emptied column's truncated flag is set: empty and truncated happens in no other way, so it is the mark of a cleaned column, needs no new column, and stops a late delta. The screen says that the output was cleaned.
- **Off by default.** An update alone must not start deleting. Turning the automatic clean on, shortening a period while it is on and a clean by hand need `confirm: true` and a dialog. They need no desktop presence: no message goes, only diagnostic text and old output.
- **14 and 30 days by default, 7 to 365.** Events are shown nowhere and 14 days bound them at about 2.8 GB at today's growth; output is shown, so it stays longer.
- **Small batches.** A batch is picked in the reader pool and written in one transaction of at most 500 rows and 8 MiB (a larger row goes alone). Between batches the clean rests as long as it worked (9 times as long while any turn runs), so chats write in between. One automatic clean does at most 1 GiB in 60 s, or 128 MiB in 30 s while a turn runs, 5 minutes after the start and then every 10 minutes.
- **The file is made smaller at a start only.** The developer asks for it, once; the daemon does it right after it opened the database, before anything else uses it. The request is taken before the work, so a daemon that dies in it does not try again at every start. It is refused above 6 GiB of data or with less free disk than twice the data and 1 GiB, when asked and again at the start, and stops after 10 minutes. From then on `auto_vacuum` is incremental and a clean gives pages back itself.
- **Not a plain `VACUUM`.** While SQLite copies the packed pages back (`BtreeCopyFile`) it does not see an interrupt: on 2.7 GB a stop took 24 s. So `VACUUM INTO` writes a packed copy into `<data folder>/lado-compact`, and the backup API copies it back 128 pages at a time in one transaction. Before the commit a stop rolls back within a second; `auto_vacuum`, the temporary folder setting and the rows stay as they were. A stopped process's leftover folder is removed at the next start.
- **A signal ends the daemon; a time limit lets it start.** SIGTERM or SIGINT during the work stops it, keeps the result (`stopped`) and ends the daemon instead of starting it: the app is being closed, the daemon has nothing to shut down yet, and going on would leave a daemon nobody waits for (the app's supervisor link counts only once an app connected). The request is gone, so the developer asks again; the dialog and the last result say so. The time limit and an error let the start go on, because AO must come up. The daemon has no run-file while it works, so afterwards it looks for another daemon once more and refuses to start beside one. The approved plan let a signal go on with the start too; the developer changed that after the review of the pull request.
- **Folding is the app's setting.** Whether a chat folds the messages before its last `/clear` is off by default and stays in the app (`ao.foldClearedChat`); nothing is deleted by it.

## Consequences

- A projection that turns out to be wrong after the period cannot be checked against the provider's words.
- `conversation_activities` shrinks in part only: Claude Code's activities hold their output in `detail_json` too. The settings show how much that is. Cleaning it means changing the import's fingerprint, and is left to another issue.
- Measured on the development machine (SSD, with other load): 2.5 GB took 34 to 39 s, 2.8 GB 36 s from the start to a serving daemon, 3.1 GB 66 s; 6 GiB was not measured. The app shows "starting" meanwhile; after 30 s it shows a slow start and goes on waiting.
- After the commit, the log's sync to the disk does not stop. A signal then ends the daemon only after it (10 to 20 s for 2.8 GB on a busy disk), with the result `completed`.
- Closing the app during the work loses it: the file stays as it was until the developer asks again.
- A daemon of another launch that opens the database while the packed pages go back fails with `SQLITE_BUSY` and ends.
- Reading what a clean could free reads through large rows, because `received_at` lies behind the payload: 976 MB in 200 KB rows took 0.7 s and 585 MB in 1 KB rows 1.8 s, both from the page cache. A cold disk was not measured.
- Not checked: Windows, where the daemon is ended without a signal. SQLite then rolls back at the next open, and the next start removes the folder.

## In this fork (agent-orchestrator-fork#93)

The decision above was made in a fork that had not taken upstream's chat since v0.15.x. Checked again here before the port:

- **The file is incremental already.** Upstream's migration `20261028124744441_telemetry_incremental_vacuum.sql` (upstream #5178, here since the v0.15.8 sync, PR #65) runs `PRAGMA auto_vacuum = INCREMENTAL; VACUUM` once, so every database of this fork gives pages back without the start-up compaction. A clean makes the file smaller from its first batch, and the settings say so (`database.shrinksItself`). The compaction stays for a file whose pages are scattered; it packs the data and makes the file a little smaller still.
- **The backup API through upstream's driver.** Upstream's `ao-sqlite` driver wraps every connection in `timestampConn`, which hides modernc's `NewRestore`; the compaction failed with «has no backup API». `storage/sqlite/lado_timestamp_backup.go` forwards it.
- **The new times need no repair.** The four TIMESTAMP columns of the two tables are written in UTC (the store and upstream's `utcTimes`), so upstream's timestamp repair finds nothing to rewrite there.
- **The chat after the upstream syncs.** Upstream's turn-less provider cycles and this fork's provider-initiated turns are written outside a prompt; the persistent host numbers only a prompt's frames, so their events have no id, are deleted after the period, and are never replayed. A provider-initiated turn has a provider turn id, so it can be the turn last sent and move the boundary. The usage-limit auto-resume reads the turn, its `RetryPrompt` (a system activity's `detail_json` and the provider input) and none of what a clean empties; its source is the turn last sent, so its events and output stay. `chat.provider.running` and `idle` are activity signals, not stored events. The open read and the safety net of a local chat read the snapshot again; a clean changes no revision, so an open chat shows the cleaned output at its next read.
- **Measured here** (2026-12-07, NVMe SSD, other sessions running, load average about 5): a copy of the owner's database of 2026-12-04, 1,146 MiB with 343,955 provider events and 21,520 activities, the default periods, the clock moved 60 days on so that the whole history was past them. From a cold page cache (`posix_fadvise` DONTNEED): the start-up compaction of the whole file took 9.1 s (3.7 s warm); one automatic round reached its limit of 60 s, cleaned 281 MiB and left a file of 755 MiB; **Clean up now** did the rest in 22.9 s (590 MiB); a compaction after it took 2.4 s (567 MiB). Opening the database with migration 0031 took about 0.1 s.
