# X-Panel v3.3 本地版：2026-12-18 QA 第四轮修复说明（后端 + 前端）

两个包：`x-panel-qa-fix-r4.zip`（后端，覆盖到 `x-panel-dev/`）、`x-panel-fe-fix-r4.zip`（前端，覆盖到前端源码根目录 `src/...`）。
**前后端要一起部署**：前端确认卡改为让服务端执行（claim 带 `execute:true`）。如果只部署了前端，旧后端会忽略这个参数，前端会自动退回原来的逐条执行方式，不会出错，但第 1 条的保护就没有了。
硬规矩不变：访客看不到、也改不了私密组和网页收藏；普通用户只碰自己的数据；写操作只能走确认卡；删除是软删，30 天内可恢复；代码里没有密钥。

## 改动一览

| # | QA 问题（第 4 轮） | 改动 | 文件 |
|---|---|---|---|
| 1 | **严重**：一张卡批量添加 QA-R4-b1..b3，QA-Group 原有的 3 个站被挪到了 QA-Sec，而且已经写进库里 | **确认卡改由服务端执行**：claim 带 `execute:true` 时，添加 / 删除 / 移动 / 修改在**一个数据库事务**里执行，只按 `id + user_id` 精确写库，不再经过原有的 `itemIcon/edit(id=0)`、`saveSort` 等接口，也不依赖前端本地列表。**卡片外改动保护**：提交前比对该用户全部站的「id → 分组」，卡片之外的站只要被改了分组、被删、或多出了不是本卡新建的站，**整批回滚**，并提示「执行时检测到卡片之外的站被改动，已整批回滚，面板没有任何变化」。新站排在目标组末尾。新建分组、批量补描述仍由前端调原有接口（需要用原有接口里的默认值和模型调用），服务端在 /result 里收尾。前端另加一道保护：首页拖拽排序保存时，只提交拖拽前就在这两个分组里的站；AI 实时刷新进行中时拖拽不保存、直接重新加载 | 后端 `aichat/exec.go`（新）、`chat.go`、`handlers.go`、`router/panel/aiV3.go`；前端 `AiChat/index.vue`、`api/panel/aiChat.ts`、`views/home/index.vue` |
| 2 | **高**：「删除今日头条」不出确认卡，模型回「我现在没法弹出确认卡，你回一句“确认删除”我就执行」 | ① 「删除 / 删掉 / 移除 X」「把 X 删了」「把 X 移到 Y」：站名、分组名都能**唯一**对上时，服务端直接出确认卡，0 次模型调用（支持「、」分隔多个站）。对不上的、批量 / 条件类的（重复、死链、全部、没描述…）、删分组，仍交给模型。访客直接回「你是访客，改不了面板里的站」，不出卡。② 模型回答里出现「回一句确认 / 没法弹出确认卡」又没出卡：按“幻觉确认卡”处理，只给 propose_changes 再要一次；还是没有，就删掉这句话并告诉用户「这次没有生成确认卡，面板没有任何改动」。③ 系统提示加了一条：绝不能让用户用文字确认，文字确认不会执行任何改动 | `aichat/direct_r4.go`（新）、`chat.go`、`prompt.go` |
| 3 | 中：B 标签页确认后，A 标签页不刷新，确认按钮还能点 | 前端用 `BroadcastChannel('xpanel-ai')` 在同一浏览器的标签页之间同步：确认 / 撤销后广播卡片状态、每条结果和面板改动，其它标签页立即刷新面板、把卡片改成已处理。只接收同一登录身份的消息。标签页切回前台时也按服务端会话校准一次 | `AiChat/index.vue` |
| 4 | 低：A 标签页刷新后卡片既没 ✓ 也没确认按钮 | 会话接口每条消息的 meta 新增 `proposalResults`（服务端记录的每条结果）；前端恢复会话时用它显示每一条的 ✓/✗。执行中（没到 20 秒）的卡显示说明，不给确认按钮；超过 20 秒没完成（`proposalRetry`）才允许再点 | `store.go`；`AiChat/index.vue` |
| 5 | 低：qa-user 的回答显示在问题上面，下面又出一条；「思考中」不消失 | 消息加了稳定 id，列表按 id 渲染（原来按下标，数组被替换后内容会落到别的位置）；流式写回按 id 找消息；简报只就地更新开场白那一条，对话开始后不再动；从缓存恢复时清掉残留的「思考中」 | `AiChat/index.vue` |
| 6 | 低：qa-user 回答里出现不存在的「网页」分组（说 2 个分组却列了 3 个） | 「我的面板有几个站 / 有多少个网站 / 几个分组」这类纯计数问题，服务端按统一口径直接回答：「面板现在共 N 个网站、M 个分组：A x、B y…」，只列真实存在的网站分组，网页收藏单独说；访客只算公开分组 | `aichat/direct_r4.go`、`chat.go` |
| 7 | 低：访客第一次打开 AI 没有访客提示 | 开场白按当前登录态立即给出：没登录就直接显示访客提示，不等简报接口 | `AiChat/index.vue` |
| 8 | 撤销 | 撤销改为调用 `POST /panel/ai/proposal/:id/undo`，由服务端按执行记录反向操作：添加的站软删；**删除的站原样恢复**（同一条记录、同一个分组，原来是“重新建一个”）并从回收站移除；移动的移回原组；修改的恢复原值。服务端时限 2 分钟（按钮仍显示 10 秒） | `aichat/exec.go`；`AiChat/index.vue` |
| 9 | 回收站：普通用户只能看自己删的 | 回收站列表除了按 user_id 过滤，还要和站本身核对：只列**本人面板里、确实处于软删状态**的站；记录错了 user_id、或站已经恢复、不属于本人的，一律不显示。恢复时同样只恢复本人的、确实被删的站。访客看不到回收站 | `smart/housekeeper.go` |
| 10 | 回收站里 QA-R4-a 出现两行 | 两行是两个不同的站（同名，先后建了两次、删了两次），不是重复记录。回收站每行现在显示删除时间（精确到分钟）和网址，方便区分 | `smart/TidyInbox.vue` |
| 11 | 新闻链接都是 news.google.com 跳转，国内打不开 | 中文地区先用 Bing 新闻，并把它的跳转链接还原成原文地址（`url=` 参数）；拿不到结果才用 Google News | `aichat/tools.go` |
| 附 | 新站没有图标 | 服务端新建的站先用空图标；前端在后台补抓网站图标并只更新这一条（失败不影响） | `AiChat/index.vue` |

## 接口变化（都是新增，旧前端可用）

- `POST /panel/ai/proposal/:id/claim`：请求可带 `execute: true`。返回新增 `executed[]`（`index/op/ok/error/itemId/groupId/fromGroupId`）和 `status`（`done/partial/failed`；还有前端要做的条目时为 `executing`）。不带 `execute` 时行为和以前一样。
- 新增 `POST /panel/ai/proposal/:id/undo` → `{ results }`。需要在路由里注册（本包的 `router/panel/aiV3.go` 已加）。
- `GET /panel/ai/session/:id`：每条消息 meta 新增 `proposalResults`。
- `/result` 回报会和服务端已有的结果合并（保留服务端记录的 itemId）。

## 部署注意

- 服务端新建站时写的字段：title、url、description、item_icon_group_id、user_id、icon_json（空图标）、sort（组内最大值 + 1）。`ItemIcon` 模型的源码不在这个部分仓库里：如果完整仓库的模型还有**必填且没有默认值**的字段（例如 open_method 有特殊默认值），请在 `aichat/exec.go` 的 `add` 分支补上。
- 第 1 条的根因：原有 `itemIcon/edit` 和首页排序保存的源码不在包里，**没能逐行确认是哪一步改了别的站的分组**。这次的做法是让确认卡不再走那两条路径，再加上事务里的卡片外改动核对。如果以后在手动添加、拖拽时还出现站被挪走，问题就在原有接口里，请把 `itemIcon` 接口的源码发我。

## 测试结果

后端在只含 aichat / smart / models 的最小模块里（Go 1.25，stub models）：

- `go vet ./...`：通过
- `go test -count=1 ./api/...`：**76 个用例全过**（前三轮 67 个 + 本轮新增 9 个），连跑 3 次稳定
  - TestR4BatchAddNoDisplacement：批量添加 3 个站，原有的站一个都没换组；新站在组尾；第二个标签页再确认被拒，不会重复添加；会话接口带出每条结果
  - TestR4DirectDeleteCardExecUndo：「删除今日头条」0 次模型调用出卡；服务端执行后软删并进回收站；撤销后原记录回到原分组，没有多出副本，回收站清空
  - TestR4DirectMoveAndGuest：「把 Pixlr 移到谷歌」直接出卡；名字对不上交给模型；访客「删除 今日头条」被拒，不出卡、没删
  - TestR4TextConfirmGuard：模型让用户“回一句确认删除” → 自动补出确认卡；补不上 → 那句话被删掉，并提示没有生成确认卡
  - TestR4CountDirect：计数直出，只列真实分组；访客只算公开分组
  - TestR4TrashOwnOnly：普通用户只看到、只恢复自己删的站；记错 user_id 的记录也不会显示
  - TestR4CheckForeign、TestR4Intents、TestR4UnwrapNewsLink（单元）
- 两个旧用例改了提问措辞（不改断言）：`TestGuestIsolation`、`TestR2PhantomCard` 原来用「帮我把 Pixlr 删掉」「把 Youtube 移到视频资讯」测试模型路径，这两句现在走服务端直出，改成了不会被直出的说法
- 没跑 `-race`；没在真实模型上跑

前端：见 `FE-FIX-R4-NOTES.md`。

**请在完整仓库再跑一次：`go vet ./...`、`go test ./...`、`go build ./...`；前端 `pnpm install && pnpm run build`。**
