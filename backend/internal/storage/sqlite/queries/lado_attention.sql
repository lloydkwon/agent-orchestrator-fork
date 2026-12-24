-- name: ListLadoWorkersAwaitingInput :many
-- LADO fork (agent-orchestrator-fork#46, service/ladoattention): the running
-- workers of a project's LADO tasks that wait for the developer, whose
-- session still has an open needs_input notification. AO raises one for a
-- session it shows waiting_input or blocked, and the LADO watch one (source
-- key lado-await:) for a worker that rests after asking its owner or stays
-- quiet past the project's await time. Each open notification is a row, the
-- oldest first.
SELECT e.task_id, e.session_id, e.role, n.created_at
FROM notifications n
JOIN lado_executions e ON e.session_id = n.session_id
JOIN lado_tasks t ON t.id = e.task_id
JOIN sessions s ON s.id = e.session_id
WHERE t.project_id = sqlc.arg(project_id)
  AND n.type = 'needs_input'
  AND n.resolved_at IS NULL
  AND s.is_terminated = 0
ORDER BY n.created_at, e.session_id;

-- name: ListIdleLadoAwaitSessions :many
-- LADO fork: the sessions whose open needs_input row the LADO watch raised for a
-- worker idle after asking its owner. The watch resolves that row itself while
-- the worker stays idle, so restart reconciliation leaves these sessions alone.
SELECT DISTINCT n.session_id
FROM notifications n
JOIN sessions s ON s.id = n.session_id
WHERE n.type = 'needs_input'
  AND n.resolved_at IS NULL
  AND n.source_key LIKE 'lado-await:%'
  AND s.is_terminated = 0
  AND s.activity_state = 'idle';
