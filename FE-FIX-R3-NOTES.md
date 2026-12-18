# X-Panel 前端：QA 第三轮修复说明（2026-12-18）

本包只含改动过的前端文件（按仓库相对路径 `src/...`），直接覆盖到前端源码目录即可。没有改后端，没有新增依赖。

## 改动一览

| # | 问题 | 改动 | 文件 |
|---|---|---|---|
| 1 | 访客 AI 对话和「访客模式」提示在登录后还留在 AI 抽屉里 | 根因：登录页本来就调用了 `clearCrossAccountLocalCache()`，但 AI 的本地缓存键不在清理名单里；首页重新挂载时又把访客的消息和会话 id 从 localStorage 读回来。① `authCache.ts` 新增 `AI_CHAT_CACHE_KEYS` / `clearAiChatLocalCache()`（同时清 localStorage 和 sessionStorage），并接进 `clearHomeAccountLocalCache()`，所以登录、退出、切号、1001 失效这些原有清理路径都会一起清掉 AI 缓存。② AI 缓存加归属标记 `xpanel-ai-owner`（访客 = `guest`，登录 = token 的 FNV 短哈希，不存明文）；组件挂载时归属对不上就整份丢弃。③ 组件内 `resetForAuthChange()`：token 一变（watch）或收到 `AUTH_ACTIVE_SESSION_CHANGED_EVENT`，就中止进行中的流、清空消息/会话 id/简报缓存/撤销计时器/输入框；抽屉开着就按新身份重新拉简报。④ `authEpoch` 代数保护：切换前发出的流、简报、执行结果回来时发现身份已变就丢弃，不会写进新用户的对话。⑤ 简报返回 `anonymous:true` 时按访客处理。AI 对话没有放在 Pinia 里，不用另外清 store | `src/utils/authCache.ts`、`src/components/AiChat/index.vue`、`src/api/panel/aiChat.ts` |
| 2 | 搜索框按 Enter，本地明明有匹配也弹出 Google | SearchBox 新增可选 prop `localEnter(keyword) => boolean`。按 Enter 先交给首页：本地过滤已开启且有结果，就打开第一个本地匹配（按该站自己的打开方式），关键词和过滤结果保留；没有本地匹配（或没开本地过滤）才走外部搜索引擎。**Ctrl/⌘/Shift + Enter**，或点放大镜按钮 = 明确要外部搜索。输入法组字时的回车照旧忽略 | `src/components/deskModule/SearchBox/index.vue`、`src/views/home/index.vue`（`openFirstLocalMatch`，桌面端和移动端两个 SearchBox 都已接上） |
| 3 | Ctrl+K 命令只认英文且区分大小写（`>trash` 不行，`回收站` 也不行） | 新增 `CMD_ALIASES`（简体/繁体/英文/拼音和首字母）：回收站/回收/恢复/已删除/trash/restore/hsz；整理/帮我整理/整理面板/tidy；体检/健康报告/检测/死链/scan/health；AI 助手/助手/ai。`cmdMatch()` 不区分大小写、忽略空格。**不带 `>`** 时输入命令名或别名也会列出命令：完全一致的排第一（回车直接执行），部分匹配的排在站点后面，站点照常显示。拉丁字母别名有最短长度要求，避免误触（例如 `email` 不会匹配到 `ai`）。中文输入法打出的全角 `＞`、`》` 也算命令前缀 | `src/components/smart/CommandPalette.vue` |
| 4 | 确认删除卡后面板不实时刷新、图标重复 4–7 秒；刷新后已确认的卡变回待确认、站点又出现 | ① 执行完先把卡片状态写进 localStorage，再回报结果（以前是回报后才保存，中途刷新卡片就复活）。② `/result` 回报改成 `reportResults()`：失败最多重试 3 次（递增退避）；仍失败就记在消息的 `unreported` 上，下次挂载或打开抽屉时补报，卡片上提示「稍后会自动补报」。③ 执行成功的条目汇总成 `ops`（add/edit/move/delete/create_group/batch_fill），用 `CustomEvent('xpanel:items-changed', { detail: { ops } })` 发给首页；首页 `applyLiveItemOps` 先在本地删除/移动（分组计数立刻变化），再 `getList()` 整表校准。新增/修改/回收站恢复走整表刷新（TidyInbox 原来就会发这个事件）。④ `dedupeGroupItemsById`：`getList` 结果和本地更新后都按 id 去重（跨分组也算），解决 key 重复导致图标残留成两份的问题。⑤ 恢复会话：`syncProposalStatus()` 读 `/panel/ai/session/:id` 每条消息的 `meta.proposalStatus` 来校准卡片：done/partial/failed 显示「已处理」，不再给「确认」；cancelled 显示已取消；executing 显示说明（20 秒后才能再点）；pending 才给「确认」。挂载和每次打开抽屉都会校准。⑥ 某一条执行失败时，在条目后显示 `✗ 原因`，并回报 `ok:false`；claim 网络失败时卡片上显示原因，可以再点一次。⑦ edit 用 claim 返回的完整字段整条提交，分组取 `c.groupId`（后端已补齐），取不到才用 snapshot | `src/components/AiChat/index.vue`、`src/views/home/index.vue` |
| 5 | 两个标签页同时确认，输的一方按钮被静默去掉 | claim 返回 `code:-1` 时，把服务端 `msg` 原样显示在卡片上（新增 `.ai-chat-notice`，刷新后还在），同时弹 warning，再按服务端状态校准卡片（已处理就显示已处理，不再给「确认」）。不再静默复位 | `src/components/AiChat/index.vue` |
| 6 | Ctrl+K 高亮显示不对 | 源码里**没有标题文字的匹配高亮**（没有 `<mark>`，也没有按偏移拆分的代码），能找到的「高亮」只有选中行 `.cp-row.on`。修了它的两个错位问题：① 原来用 `@mouseenter` 跟随鼠标，用 ↑↓ 键滚动列表或结果异步追加时，静止鼠标下面的行会抢走高亮；现在改成 `@mousemove`，并且只有坐标真的变化才算。② 语义补充、查网址这类结果异步到达、行数变少时，把 `active` 夹回范围内，高亮不会落在已经消失的行上 | `src/components/smart/CommandPalette.vue` |
| 7 | AI 回答里同一个链接出现两行 | ① 命中站点列表按归一化网址去重（忽略协议、`www.`、域名大小写、末尾 `/`、`#` 锚点），原来只按 id 去重，同一网址收藏两次就会出现两行。② Markdown 渲染：同一列表里重复网址的行只保留第一行；同一行里「`[站名](网址)` 后面又跟一遍网址」或「`[站名](网址)（网址）`」只保留链接，去掉多余的裸网址和空括号 | `src/components/AiChat/safeMarkdown.ts`、`src/components/AiChat/index.vue` |
| 8 | SSE 解析：注释行和心跳 | 手写解析器按 SSE 规范重写：`:` 开头的注释行（`: ping`）忽略；`event:` / `data:` 冒号后的空格可有可无；去掉 `\r`（兼容 CRLF）；流结束时没有结尾空行的最后一个事件也会处理（以前会丢掉，表现为「AI 无响应」）。`progress` 带 `heartbeat:true` 时把这个标记传给回调；AI 组件收到心跳时，如果已经在出字或已有状态就不改动，绝不当正文 | `src/api/panel/aiChat.ts`、`src/components/AiChat/index.vue` |

## 怎么验证的

沙箱能联网：装了一份精简依赖（vue 3.3、naive-ui 2.36、pinia、vue-router、vue-i18n、vue-tsc 1.8、vite 4.5 等）。仓库里只有 `package.json` + `src/`，没有 vite.config / tsconfig / index.html，所以另外写了最小配置，`@` 指向 `src`，`virtual:svg-icons-register` 用空模块代替，没接 tailwind。

- `vue-tsc --noEmit`：改动前后都是 12 个错误，**完全是同一批**。全部是既有页面里 `<NInput :input-props="{ enterkeyhint, autocorrect… }">` 和我装的 naive-ui/vue 版本类型不匹配（UploadFileManager、UserInfo、Users、Verification、IconEditor、EditItem、login），和本次改动无关。**本次改动没有引入新的类型错误。**
- `vite build`：通过（只有分包体积超过 500 kB 的提示）。
- 用 Node 跑了几个小测试：
  - SSE：`: ping`、`event:delta`（冒号后无空格）、CRLF、注释行和事件在同一块、最后一个 `done` 没有结尾空行，全部解析正确；心跳 progress 传出 `heartbeat=true`。
  - 命令匹配：`trash/Trash/TRASH/tr/回收站/回收/恢复/hsz` → 回收站；`整理/帮我整理/帮我整理一下` → 整理；`体检/健康报告/死链` → 体检；`AI 助手/ai` → AI；`email`、`github` 不匹配任何命令。
  - Markdown 去重：列表里网址相同（含末尾 `/` 差异）的行只留一行；`[GitHub](https://github.com/) https://github.com` 只渲染一个链接；同一网址只出现在裸链接里时不删。站点列表去重：`https://a.com/` 和 `http://www.A.com` 视为同一个。
- 没在浏览器里实际点过（沙箱没有运行中的后端）。请在部署环境复测：访客聊天后登录 / 退出 / 切号；搜索框按 Enter；Ctrl+K 输入「回收站」「trash」「>Trash」「＞回收」；确认删除卡后立刻看分组计数、刷新页面看卡片状态；两个标签页同时点确认。

## 没修 / 需要注意

- **#6**：代码里没有标题文字的匹配高亮，只修了选中行高亮的错位。如果 QA 说的是「输入关键字时标题里的字没有正确标出来」，那是新功能，需要 QA 给截图确认后再做。
- **#4**：图标重复的确切原因无法复现（没有后端）。已从两头处理：按 id 去重和本地实时更新。如果后端 `getListWithGroups` 本身返回了重复条目，前端现在会隐藏它们，但建议后端也查一下。批量补描述、新建分组没有 itemId，只能靠整表刷新。
- 撤销（10 秒内）执行后仍走整表刷新，没有做就地更新。
- 本地验证用的是精简依赖和临时配置，请在完整仓库再跑一次 `pnpm install && pnpm run build`（`run-p type-check build-only`）。
