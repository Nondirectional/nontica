# 任务级上下文文件：随任务附带文件落盘到 cwd/.nontica/context/

## Goal

v1.5 子任务 A：POST /api/tasks 与 nontica task create 可附带文件列表；task 表 context_files JSONB；ClaimedTask.context_files；daemon claim 后落盘到 <cwd>/.nontica/context/，任务简报列出清单。CLI 用路径，HTTP 用 base64 内容。

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
