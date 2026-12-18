# X-Panel 前端：2026-12-18 QA 第四轮修复（配合后端 x-panel-qa-fix-r4.zip）

覆盖到前端源码根目录（文件在 `src/` 下，路径和仓库一致）。

| 文件 | 改动 |
|---|---|
| `src/api/panel/aiChat.ts` | `aiClaimProposal(id, indexes, execute = true)`，带 `execute:true` 让服务端执行；新增 `aiUndoProposal`、`AiExecItem`、`AiClaimResult` 类型 |
| `src/components/AiChat/index.vue` | ① 确认：添加 / 删除 / 移动 / 修改交给服务端执行，前端只做新建分组、批量补描述；旧后端（返回里没有 `executed`）自动退回原来的逐条执行。② 撤销调用服务端的 undo（删除的站原样恢复）。③ 用 BroadcastChannel 在标签页之间同步卡片状态、结果和面板改动；切回前台时按服务端校准。④ 会话恢复用 `proposalResults` 显示每条 ✓/✗；执行中的卡不给确认按钮，超过 20 秒没完成才允许再点。⑤ 消息有稳定 id，按 id 渲染和写回；简报只更新开场白那一条；恢复缓存时清掉残留的「思考中」。⑥ 没登录时立即显示访客提示。⑦ 新建的站在后台补抓图标 |
| `src/views/home/index.vue` | 保存拖拽排序时只提交拖拽前就在这两个组里的站（防止把别处的站顺带改到这个组）；AI 实时刷新进行中时拖拽不保存、直接重新加载；实时刷新完成后重算目录 |
| `src/components/smart/TidyInbox.vue` | 回收站每行显示删除时间（精确到分钟）和网址，同名的站能分清 |

自检：`vue-tsc --noEmit` 只剩 12 个原有错误（NInput 的 `input-props` 类型，在没改动的文件里，和这次无关），本次改动的文件 0 个错误。完整的 `vite build` 在沙箱里超时没跑完，**请在完整仓库跑 `pnpm install && pnpm run build`。**
