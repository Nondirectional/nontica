# Error Handling

> How errors are handled in this project.

---

## Overview

<!--
Document your project's error handling conventions here.

Questions to answer:
- What error types do you define?
- How are errors propagated?
- How are errors logged?
- How are errors returned to clients?
-->

(To be filled by the team)

---

## Error Types

<!-- Custom error classes/types -->

(To be filled by the team)

---

## Error Handling Patterns

<!-- Try-catch patterns, error propagation -->

(To be filled by the team)

---

## API Error Responses

All human/daemon handlers answer with `{"error": "<message>"}` and a matching HTTP status via `writeError`; the CLI surfaces it as `server returned <status>: <message>`.

Conversation routes (since 11-29-agent-chat, `internal/handler/conversation.go`):

| Status | Message | Trigger |
|---|---|---|
| 400 | `title must be a non-empty string of at most 200 characters` | `PATCH …/conversations/{id}` |
| 404 | `conversation not found` | cross-workspace or unknown id (also `project not found` on create with a `project_id`; no `project_id` at all is a valid **workspace-level** conversation since 11-30, not an error) |
| 409 | `conversation is archived` | send to an archived conversation |
| 409 | `conversation is busy` | a turn is queued/dispatched/running (checked under FOR UPDATE) |
| 503 | `workspaces root is not configured on this server` | project-less turn while the server has no HOME and no `NONTICA_WORKSPACES_ROOT` (`workspaceCwd` fails); no task row is inserted |
| 409 | `conversation has active tasks; cancel or wait for them first` | archive while busy |
| 409 | `conversation agent no longer exists` | agent row deleted after creation |
| 409 | `agent has %d conversation(s); archive them first` | `DELETE …/agents/{id}` with unarchived conversations |

---

## Common Mistakes

<!-- Error handling mistakes your team has made -->

(To be filled by the team)
