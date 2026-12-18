# X-Panel v3.3 本地版：2026-12-18 QA 第三轮修复说明（后端）

本包只含第三轮改动过的文件（按仓库相对路径），直接覆盖到 `x-panel-dev/` 即可（第一、二轮的修复都已包含在这些文件里）。
硬规矩没有放松：访客看不到/动不了私密组和网页收藏；普通用户只碰自己的数据；写操作一律走确认卡；删除软删 30 天；代码里没有任何密钥，模型配置只在服务端使用、不出现在任何接口返回里。

> ⚠️ 本仓库是**部分仓库**（只有 aichat / smart / models / router 几个目录），测试在最小模块里跑的。
> **请在完整仓库再跑一次：`go vet ./...`、`go test ./...`、`go build ./...`**（`go build` 需要 `dist/`，前端没构建时放个占位 `dist/index.html`，别提交）。

## 改动一览

| # | QA 问题 | 根因 | 改动 | 文件 |
|---|---|---|---|---|
| 1 | 死链报告说「疑似 17 个」，只列了 4 个（“DNS Check、Whoer、IP125、IP111 等”） | check_links 把前 20 条名单交给模型，模型自己挑着写、用“等”省略 | ① 名单由服务端写好：每类（死链/疑似）逐条列 **站名 + 网址 + 分组 + 原因**（404 页面不存在 / 连接超时 / 域名解析失败 / 证书错误 / 服务器错误 5xx…），最多 30 个，超出写「另 M 个」，**数量 = 列出 + 另 M**，同源生成不可能对不上。② 「检测死链 / 有死链吗 / 哪些网站打不开」这类只读问题**服务端直出**，0 次模型调用（带删除/清理的仍交给模型走确认卡）。③ 模型自己调 check_links 时，工具结果给全部站名+原因（>60 个时写明剩余数），并告诉它“完整名单由系统附上，不要自己列”；回答里漏了名单上的任何一个站，服务端在回答末尾追加「完整检测结果：…」。④ 对话结果（JSON / SSE `done`）新增 `linkReport`：`deadCount/suspectCount/dead[]/suspect[]`（全部条目，不截断，含 id/title/url/group/status/fails/reason） | linkreport.go（新）、tools.go、chat.go、prompt.go |
| 2 | 普通用户 qa-user 对话里直接出现模型服务原始报错 401 "Invalid API key"（authentication_error），管理员同一面板正常 | AI 设置（module_config 里的 aiConfig）**按 user_id 存**，接线 `aiV3Config(userID)` 用“当前登录用户”的那一行去读：普通用户没有配置（或残留一份旧的/空的），于是拿错误密钥调模型；`FriendlyError` 又把“含中文、80 字以内”的报错原样透传 | ① 新增 `PanelConfigOwner`：AI 设置归属 = 最早创建的未删除管理员（role=1），没有管理员时取最早的用户。对话、语义检索、粘贴网址识别、后台管家**一律读管理员那一份**（`Deps.PanelConfig` + `aiV3Config` 双保险），普通用户和公开模式访客都一样；配置不通过任何接口返回。② 模型服务非 2xx 统一成 `ProviderError`，给用户的中文：401/403/404 →「AI 服务暂时不可用（模型配置有误），请联系管理员」；429 →「AI 服务这会儿太忙，过一分钟再试」（响应提到 neurons/quota → 额度用完）；5xx →「AI 服务暂时出错了，稍后再发一次试试」；连不上 →「暂时连不上 AI 服务…请联系管理员」；其它 4xx →「AI 服务拒绝了这次请求…」。③ 原始状态码 + 响应体（截 300 字、抹掉 Bearer/sk-/api_key 样式的串）只写服务端日志 `[ai-v3] model provider error: …`。④ `FriendlyError` 兜底：任何含 401/403/invalid api key/authentication/unauthorized 的字符串都换成上面的配置提示，不透传。⑤ “还没配置模型地址”的提示改成「请联系管理员…」 | panelconfig.go（新）、llm.go、chat.go、handlers.go、smart/handlers.go、aiV3.go |
| 3 | 51 秒的一轮仍然 network error（部署版可能是 55 秒心跳） | 心跳间隔远大于反代 / Tailscale Funnel 的空闲超时 | handlers.go 心跳确认是每 8 秒一次 `progress {"text":"思考中","heartbeat":true}`（开头立即发一次 progress，第一次心跳在 ≤8 秒），新增环境变量 **`XPANEL_SSE_HEARTBEAT`**（`8s` / `5`（秒）/ `4500ms`，默认 8 秒，自动夹在 3~15 秒之间）。**55 秒太长**：nginx `proxy_read_timeout` 默认 60 秒，很多 CDN/反代 30 秒，Tailscale Funnel 对长时间无数据的连接也会断；两次心跳间的空档一超过它们的空闲超时就会被掐。请确认部署的是本包的 handlers.go，并且没有把这个变量设到 55 | handlers.go |
| 4 | D-3：确认删除卡后刷新，站又回来了，卡也变回“待确认” | 链路 claim → executing → 前端 itemIcon/deletes → 前端 /result → done。最后一步没到（回调失败、刷新/关页发生在执行或 10 秒撤销窗口里），库里一直是 `executing`，会话接口只回 `proposalStatus:"executing"`，前端把不认识的状态当 pending 又给了“确认”；另外 /result 没有状态保护，迟到的 cancelled 能把 done 改掉 | ① **服务端按数据库核对**（`ReconcileProposal`）：卡停在 executing 时，会话接口 / claim / 空回报的 /result 都先核对每条改动是否已生效（删除=站已软删；移动=已在目标组；改名/描述/网址=字段一致；添加=该网址已在目标组；新建分组=已存在）；**全部生效就由服务端记 done**（删除顺便记回收站），不依赖前端回报。② **卡一旦确认永不回到 pending**：`SetProposalStatus*` 拒绝写 pending，状态更新都带条件。③ 执行中超过 20 秒且还有没生效的条目：会话 meta 增加 `proposalRetry:true`（状态仍是 executing）；再次确认用最新数据重新校验，**已删的站被拒**，原因写「《X》已经删除过了（在回收站里，30 天内可恢复），不会重复执行」；重新确认后一条可执行的都没有 → 服务端直接收尾。④ /result：cancelled 只能从 pending/executing 变过去（已完成的卡不被迟到的取消改掉）；已取消的卡不再接受结果；前端报“删除/移动成功”但数据库里没生效（也没撤销）→ 记失败「服务端核对：改动没有生效」；撤销的删除会从回收站记录里去掉 | proposal_state.go（新）、chat.go、store.go |
| 5a | 回答里同一个链接出现两行 | 模型重复输出 | 模型生成的回答里，列表行（`-` / `1.` 开头）按「标题 + 规范化网址」去重，只留第一次；正文段落不动；服务端直出的回答（列举/新闻/死链/整理）本来就按条目生成，不做这一步，免得把同名同址的两个站并成一个 | linkreport.go `DedupeLinkLines`、chat.go |
| 5b | 「本地新闻」返回外国来源 | Bing 新闻源没带市场参数（按服务器出口 IP 猜地区，走代理时常是美国），“本地”又被当关键词 | 新闻工具支持地区：环境变量 **`XPANEL_NEWS_REGION`**（zh-CN 默认 / zh-TW / zh-HK / en-US / en-GB / ja-JP），Google 用 `hl/gl/ceid`，Bing 加 `mkt/setlang/cc`；中文问题一律走中文地区（配置成非中文时退回 zh-CN），纯英文问题用配置值，没配置时 en-US。「本地/本市/当地/身边/附近/同城」换成 **`XPANEL_NEWS_CITY`**（如“上海”），没设就换成“国内”。本仓库里**找不到面板自己的“地区”设置**，所以用环境变量；完整仓库里如果有，可以在 `NewsRegionFor` 里改读它 | tools.go |
| 附 | 测试中发现：「删除今日头条」被当成新闻意图，直接回了新闻 | 新闻意图只排除了“网站/站点/收藏” | 带写操作动词（删除/移到/添加/改名/修改…）的不再算新闻意图 | topics.go |

新增文件：`aichat/panelconfig.go`、`aichat/proposal_state.go`、`aichat/linkreport.go`、`aichat/qa_fix_r3_test.go`、`smart/qa_fix_r3_e2e_test.go`。
旧测试的调整：`smart/e2e_test.go` 的 TestCheckLinksTool、`smart/qa_fix_r2_e2e_test.go` 的 TestR2CountsConsistent 把提问从「有死链吗 / 检测死链」改成「链接都还好吗」——前两种现在服务端直出、不再调模型，而这两个用例要测的是模型调用 check_links 的路径；断言没变。`e2e_test.go` 的 env 加了一个 `cfg` 字段供新用例借用假模型配置。

## 接口变化（对前端兼容，都是新增字段）

- `POST /panel/ai/chat` 结果（JSON `data` / SSE `done`）：新增可选 `linkReport`（只有本轮做了死链检测才有）。没有新增 SSE 事件类型。
- `GET /panel/ai/session/:id` 每条消息 meta：除 `proposalStatus` 外新增 `proposalRetry`（bool）。
- `POST /panel/ai/proposal/:id/claim` 重新确认时 `rejected[].reason` 对已删除的站给出明确文案；卡已被服务端核对为完成时返回 `code:-1`「这张确认卡已经处理过了（已执行完成），刷新即可看到结果」。

## 部署注意

- 新环境变量：`XPANEL_SSE_HEARTBEAT`（默认 8s，3~15s）、`XPANEL_NEWS_REGION`（默认 zh-CN）、`XPANEL_NEWS_CITY`（可选）。
- AI 设置现在是**面板级**：只有管理员那一份生效。普通用户自己的 aiConfig（如果有）被忽略。建议前端把“AI 设置”页只给管理员看/改（后端读取已经只读管理员的）。
- `getAIConfig` 的源码不在这个部分仓库里：修复方式是把管理员的 user id（以及 role=1）放进传给 `getAIConfig` 的上下文，不管它内部按什么读，读到的都是管理员那一份。请在完整仓库确认 `getAIConfig` 只依赖 `userInfo`。
- 模型服务报错的原文只在服务端日志里（`[ai-v3] model provider error: status=… body=…`），排查 401 看日志即可。

## 测试结果

在只含 aichat / smart / models 的最小模块里（/tmp/tc，Go 1.25，stub models）：

- `go vet ./...`：通过
- `go test -count=1 ./api/...`：**67 个用例全过**（前两轮 51 个 + 本轮新增 16 个），连跑 3 次稳定
  - aichat（单元）：TestR3LinkReportCounts、TestR3LinkIntent、TestR3DedupeLinkLines、TestR3ProviderErrorFriendly、TestR3PanelConfigOwner、TestR3HeartbeatInterval、TestR3NewsRegion、TestR3NoRevertToPending、TestR3NewsIntentNotForWrites
  - smart（端到端，假模型）：TestR3DeadLinkDirectFull（17 个疑似全列、结构化 17 条、0 次模型调用）、TestR3DeadLinkModelPathAppends（模型只写 4 个加“等”→ 服务端补全）、TestR3ProviderErrorNotLeaked（401 在 JSON 和 SSE 里都不含原文/密钥）、TestR3PanelConfigForEveryone（普通用户、访客都读管理员配置）、TestR3HeartbeatEarly（心跳 3 秒、模型 4 秒出字，心跳先到）、TestR3ConfirmNeverRevertsToPending（执行了但没回报 → done；部分执行 → 执行中 + 20 秒后可重新确认且已删的被拒；全部生效后重新确认 → 已完成；迟到的取消不覆盖 done；报成功但没删 → 失败；全程无 pending）、TestR3DuplicateLinkRow
- `api/api_v1/panel/aiV3.go` 用 base / global / getAIConfig 的 stub 过了 `go vet`
- 没跑 `-race`（沙箱没有 gcc）；没在真实 Workers AI / Gemma 上跑

## 需要改前端（src/，本包没有源码）

1. **访客对话 + 「访客模式」横幅登录后还在**：任何鉴权变化（登录、退出、切换账号、token 过期后重新登录）都清空 AI 状态——会话 id、消息、确认卡、访客标记/横幅，并重新拉 `/panel/ai/brief`。
2. **Bookmarks 搜索框按 Enter**：先在本地匹配，有结果就打开第一个本地结果；只有本地没有任何匹配时才跳 Google。
3. **Ctrl+K 命令面板**：加中文别名「回收站」「整理」「体检」「AI」（以及拼音 huishouzhan/hsz、zhengli/zl、tijian/tj），匹配不区分大小写（`ai` / `AI` / `Ai` 都能命中）。
4. **删除确认后实时刷新**：确认卡执行完（以及撤销、回收站恢复后）立即刷新分组列表和计数，并清掉已删的站卡片；同时修掉执行后出现**重复卡片/重复站点块**的问题（按 id 去重后再渲染）。
5. **Ctrl+K 高亮小 bug**：键盘上下移动 / 鼠标悬停后高亮项和实际回车打开的项不一致（或列表刷新后高亮停在旧位置）；列表变化时把高亮重置到第一项，并以同一个 index 决定回车打开哪一项。
6. 确认卡状态：恢复会话时读 `meta.proposalStatus`——**只有 `pending` 才显示“确认”**；`executing` 显示“执行中”，`proposalRetry:true` 时显示“未完成，可重新确认”（再点走 claim，后端会重新校验）；`done/partial/failed/cancelled` 显示结果。不要用 SSE `proposal` 事件里缓存的 `status:"pending"` 覆盖服务端状态。执行完一定回报 `/result`（失败也报 `ok:false`），撤销要带 `undone:true`。
7. 可选：对话结果里有 `linkReport` 时，可以渲染成表格（站名/分组/原因），并给死链一个“生成删除确认卡”的按钮；正文里已经有完整名单，不渲染也不影响。

## 本轮没修 / 需要确认

- `getAIConfig` 源码不在包里（见“部署注意”）；如果完整仓库里普通用户还能通过别的接口（例如 AI 设置页）读到 aiConfig，需要在那个接口上限制为管理员，并且不要把 APIKey 回传给前端。
- 面板本身没有“地区”设置可读，新闻地区用环境变量；“本地”没有城市配置时按“国内”处理。
- 部署版是不是真的 55 秒心跳无法从源码确认（包里一直是 8 秒）；请确认线上跑的是本包代码，并检查 `XPANEL_SSE_HEARTBEAT`。
- 死链名单的准确性仍取决于检测本身（“疑似”= 只失败过一次，可能是对方拦截探测），这轮只保证数量和名单一致、不被截断。
