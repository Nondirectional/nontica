# Hide the status-only activity block while a round is still streaming

## Goal

While a round is still streaming and its result is still empty, a status-only round (e.g. a legacy persisted running row, or a status row from an older daemon) still renders the「执行过程 · 共 N 条」block until the first text delta arrives. Pass the streaming flag into the round layout so a status-only trailing round is treated as empty while streaming.

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
