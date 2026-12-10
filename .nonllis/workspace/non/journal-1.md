# Journal - non (Part 1)

> AI development session journal
> Started: 2026-12-10

---



## Session 1: 项目页改为左侧列表 + 右侧内嵌编辑表单
<!-- nonllis:session 1 -->

**Date**: 2026-12-10
**Task**: 12-10-projects-master-detail
**Branch**: `main`

### Summary

项目页从单列表格 + 弹窗改为与 Agents 页同构的 master-detail：左侧 SidebarPanel 列表、右侧内嵌 ProjectForm；store 新增 selectedProjectId（独立 revision key）；上下文文件契约原样保留并在保存后显式重置文件状态；评审 26 条变异测试无 blocker，3 处 should-fix 已修；tsc 0 错误、821 测试通过、build 正常。

### Decisions

- 上下文文件保持弹窗时代的契约（选择器从空开始、动了才整体替换、不逐个移除已保存文件）——API 只回 {path,size}，客户端没有内容可重发
- 列表行右端不放状态点：项目没有在线 / 离线语义，第二行直接是根目录，完整信息进 title
- 创建与编辑成功都以服务端响应 upsertProject：keyed 表单从 prop 取基线，不 upsert 则「保存→切走→切回」基于旧基线算 diff（Agents 只在 create 路径需要）
- 指令 Textarea 保持 rows=5（评审指出 rows=10 是 PRD 未声明的改动）

### Git Commits

| Hash | Message |
|------|---------|
| `2d39aa4` | feat(desktop): 项目页改为左侧列表 + 右侧内嵌编辑表单 |
| `796b85b` | docs(spec): 记录项目页 master-detail、上下文文件契约与选中状态约定 |

### Testing

- [OK] store/realtime.test.ts +3（selectProject 只 bump projectSelection / removeProject 清选中 / applySnapshot 保留、setCurrentWorkspace 清）
- [OK] features/projects/project-list.test.ts 5 例
- [OK] features/projects/ProjectForm.test.tsx 16 例（迁移原 ProjectDialog 9 例 wire 契约 + 重基线化 / 删除禁用态 / 拖放置位）
- [OK] features/projects/ProjectsPage.test.tsx 23 例（空态 / 行形状 / 选中回落 / 新建 / 卸载后响应 / 删除四类 / 折叠条）
- [OK] App.test.tsx +1（rail → 项目页 wiring，无 table / dialog）

### Status

[OK] **Completed**

### Next Steps

- 工作区有 5 处本任务之前就存在的未提交改动待用户处置：electron.vite.config.ts（strictPort）、.pi/settings.json 删除、spec/index.md、spec/backend/database-guidelines.md、spec/guides/code-reuse-thinking-guide.md
- 未保存更改时切换行 / 离开页面的拦截提示（与 Agents 一致的已知限制）
- 指令框是否加高（rows）待用户定
