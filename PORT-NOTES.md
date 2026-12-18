# X-Panel 本地版：面板 AI v3.3 + smart 移植说明

把 π-Panel（CF 版）v3.3 的 `worker/aiChat` + `worker/smart` 用 Go（gin + gorm + SQLite/MySQL）重写，逻辑照 TS 版走，前端（`src/components/AiChat`、`src/components/smart`）不用改。
没有抄任何闭源上游代码。

## 怎么装

1. 把压缩包里的文件按相对路径覆盖到 `x-panel-dev/`。
2. **删掉两个旧文件**（zip 没法表示删除）：
   - `api/api_v1/panel/aiChat.go`（v2.54 旧 AI，ReAct 文本协议，已被 aichat 子包完全替代，没有别处引用）
   - `api/api_v1/panel/aiChat_test.go`
3. `go build ./...`（项目有 vendor/，新代码没有引入任何新依赖）。
4. 3 个改动文件的具体改法见 `MODIFIED-FILES.diff`（已经写进包里的文件了，直接覆盖即可）。

## 新增 / 改动的文件

| 文件 | 说明 |
|---|---|
| `api/api_v1/panel/aichat/` | 新子包：对话编排 chat.go、模型 llm.go、工具 tools.go、校验 validate.go、会话/提议/trace store.go、检索 search.go、类别/意图 topics.go、数据口径 data.go、出站安全 net.go、提示词 prompt.go、链接检测+回收站 health.go、gin 入口 handlers.go。只依赖 `*gorm.DB`、gin、models，不碰 global，可单测 |
| `api/api_v1/panel/smart/` | 新子包：命令面板索引/语义/粘贴网址、点击统计/此刻常用、后台管家、待整理、回收站 + gin 入口 |
| `api/api_v1/panel/aiV3.go` | 接线：`global.Db`、当前用户/访客模式、`getAIConfig`（Chat* 字段优先）交给上面两个包；首次请求兜底 AutoMigrate；启动后台管家定时器 |
| `router/panel/aiV3.go` | 注册全部新路由（公开模式中间件） |
| `models/aiV3.go` | 新表的 gorm 模型 + `AIV3Models()` / `MigrateAIV3()` |
| `router/panel/A_ENTER.go` | 加一行 `InitAIV3(routerGroup)` |
| `router/panel/itemIcon.go` | 去掉旧的 `/panel/ai/chat`、`/panel/ai/brief` 两行（现在由 InitAIV3 注册） |
| `initialize/database/connect.go` | `CreateDatabase` 里注册 AutoMigrate（见下） |

### AutoMigrate 注册点（已经改好）

`initialize/database/connect.go` → `CreateDatabase()`，在原来那段 `db.AutoMigrate(&models.User{}, … &models.ItemEmbedding{})` 成功之后加：

```go
	// v3.3 面板 AI + smart（会话、确认卡、偏好、trace、点击统计、链接健康、待整理、回收站、限流）
	if err := db.AutoMigrate(models.AIV3Models()...); err != nil {
		return err
	}
```

另外 `aiV3.go` 在第一次请求时还会兜底跑一次 `models.MigrateAIV3(global.Db)`（幂等），漏了上面这步也能用。

## 路由（都在 `/api` 下，PublicModeInterceptor）

| 方法 | 路径 | 谁能用 |
|---|---|---|
| POST | `/panel/ai/chat` | 主人 + 访客。`Accept: text/event-stream` 时 SSE（事件 progress/session/delta/sites/proposal/done/error），否则 JSON `{code,msg,data}` |
| GET | `/panel/ai/brief` | 都可。只算网站导航；访客 duplicates/noDescription/noIcon 恒为 0、username 为空 |
| GET | `/panel/ai/session/:id` | 只能读自己 actor 的会话（访客读不到主人的，访客之间按 IP 隔开） |
| POST | `/panel/ai/proposal/:id/claim` | 主人。用当前数据重新校验，返回 `{changes, rejected}`；访客拒绝 |
| POST | `/panel/ai/proposal/:id/result` | 主人。删除成功且未撤销的条目记进回收站 |
| GET | `/panel/smart/index` | 都可（访客不含网页收藏/私密组），ETag + 304 |
| GET | `/panel/smart/semantic?q=` | 都可；限流 访客 15 次/分/IP、主人 90 次/分 |
| POST | `/panel/smart/inspect` | 主人；30 次/分；拒绝内网地址 |
| GET | `/panel/smart/suggest` | 主人（访客返回空） |
| POST | `/panel/smart/click` | 主人（访客忽略） |
| GET | `/panel/smart/inbox` | 主人 |
| POST | `/panel/smart/inbox/apply` | 主人；死链/重复/长期未用 → 软删进回收站，补描述直接写 |
| POST | `/panel/smart/inbox/dismiss` | 主人 |
| POST | `/panel/smart/housekeeper/run` | 主人；6 次/分 |
| GET | `/panel/smart/trash` | 主人（30 天内） |
| POST | `/panel/smart/trash/restore` | 主人 |

网关探测路由（`/panel/ai/gateway*`）没做，见“已知差异”。

## 新表（全部毫秒时间戳，显式 TableName）

`ai_session`、`ai_message`、`ai_proposal`、`ai_pref`、`ai_trace`、`item_usage`、`item_health`、`hk_finding`、`hk_state`、`smart_trash`、`rate_bucket`（另：已有的 `item_embedding` 继续用，AutoMigrate 幂等）。
与 CF 版 `migrations/0100_ai_chat.sql`、`0101_smart.sql`、`0102_rate.sql` 一一对应；`ai_model_caps`（网关能力）没建。
upsert 用 gorm `clause.OnConflict`，SQLite 和 MySQL 都能用。

## 硬规矩怎么落实的

- **访客**：`LoadPanel(guest=true)` 直接丢掉网页收藏组和私密组（及其站），所有接口、提示词、工具结果、索引都从这里取数；`ToolDefs(guest)` 不给 propose_changes / remember / check_links / site_health / inspect_url / fetch_page；`RunTool` 再按白名单拦一次；`ValidateChanges` 对访客一律拒绝；claim / result / 管家 / 待整理 / 回收站 / inspect 在 handler 里再拒一次。
- **普通用户只碰自己的**：所有查询带 `user_id`；提议按 `id + user_id` 取。
- **只通过确认卡写**：AI 只生成提议，前端执行；claim 时用最新数据重新校验（站被删、分组没了、网址已存在都会被拒）；读过外部网页/搜索结果的那一轮不接受删除（防注入）。
- **删除 = 软删 + 30 天回收站**：管家 apply 走 gorm 软删并写 `smart_trash`；AI 确认卡的删除由前端调原有 `itemIcon/deletes`（本来就是 gorm 软删），回报 result 时若站确实已软删就记进回收站；`trash/restore` 清掉 `deleted_at`；管家每轮清理 30 天前的回收站记录（站本身不物理删除）。
- **模型配置**：读面板 AI 设置（`getAIConfig`，`chatConfig()` 让 Chat* 字段优先）；代码里没有任何密钥。
- **SSRF**：网址字面量校验（同 CF 版 checkPublicUrl，另拒 `2130706433` / `0x7f.1` 这类数字写法）+ **拨号时按 DNS 解析出的真实 IP 再校验**（本地版在内网里跑，比 CF 版更需要）；逐跳校验重定向，限时限量。环境变量里配的 HTTP(S)_PROXY 被视为可信地址放行。模型接口本身不走这层（主人配的，可能是局域网网关）。

## v3.3 行为对照

| 行为 | 位置 |
|---|---|
| 新闻意图服务端直出（0 次模型调用）：Google News RSS → Bing News RSS，3 天过滤，`renderNews` + `mdLink` 转义 | chat.go `RenderNews`/`MdLink`，tools.go `NewsSearch` |
| 列举意图预取 `list_by_topic`（跨分组），“列出/所有/全部”直接排版 + `pickMaybe` | chat.go、topics.go（v3.3 词表，含“搜索”类、`/` 结尾只匹配根域） |
| web_search 每轮硬上限 2 次 | tools.go `MaxSearches` |
| 一轮 30 秒预算，超时后不再给工具 | chat.go `DefaultTurnBudget` |
| tidyReply / friendlyError / pickSites | chat.go |
| 限流：主人 30 次/分、访客 8 次/分（按 actor，计数复用 ai_trace） | chat.go、store.go |
| 模型：OpenAI 兼容 chat/completions + 原生 tools + 流式；Workers AI `/ai/run/{model}` 自动换成 `/ai/v1/chat/completions`；默认 Gemma 4 26B | llm.go |

## 测试

```bash
cd x-panel-dev
go vet ./api/... ./router/... ./models/... ./initialize/...
go test ./api/api_v1/panel/aichat/ ./api/api_v1/panel/smart/   # 新增 25 个用例
go test ./...                                                    # 全仓回归
```

（`go build ./...` 需要 `dist/`：前端没构建时放个占位 `dist/index.html` 即可，别提交。）

`smart/e2e_test.go` 照 CF 版 e2e6.mjs 改写：临时 SQLite + httptest 假模型（chat/completions 脚本 + bge-m3 向量）+ 替换出站 Transport（假 Google News / Bing），覆盖：
列举直出（Youtube 在别的组也列出、无今日头条/Gmail、0 次模型调用、已链接的站不出卡）；预取在第一次模型调用前注入；tidyReply 修链接、去 `---`/`**`；新闻直出 0 次模型调用、带来源、旧闻过滤、链接格式（含方括号/括号转义）；web_search 第 3 次被拒；修图找到 Pixlr、Muse 不算；访客看不到网页收藏/私密组、没有写工具、硬调也被拒、brief 无体检数、索引不泄露、所有主人接口被拒；确认卡 claim 重新校验 + 二次 claim 拒绝 + result 记回收站 + 恢复 + 下一轮〔备注〕；被污染的一轮拒绝删除；brief 计数；SSE 事件顺序 + 会话隔离；SSE 错误事件；访客限流第 9 次被拒；待整理去重 apply/软删/恢复/忽略/30 天清理；管家连续两次 404 记死链、403 不算；check_links 每轮只现场探测一次（最多 8 个）；索引 ETag/304、点击 + 此刻常用、语义补充、inspect 查重/拒内网。
`aichat/aichat_test.go`：SSRF 校验、拨号拦截、tidyReply、mdLink、意图识别、词表/pickMaybe、pickSites、端点换算、friendlyError、校验上限。

## 已知差异 / 风险

- **没做强模型网关分档**（CF 版 router.ts 的 AI_GATEWAY_URL / AI_STRONG_MODEL / 探测路由 / ai_model_caps）。本地版一律用面板 AI 设置里的对话模型。要做的话在 `chat.go` 的 `Chat(...)` 调用处加一层即可。
- **局域网站点不做死链检测**：内网字面量地址直接跳过；域名解析到内网的探测结果记为 -1（不算失败），避免把 NAS、路由器后台误报成死链。CF 版没有这个问题（它根本连不到内网）。
- **Gemini 提供商**：只在 BaseURL 是 `generativelanguage.googleapis.com` 时换成 Google 的 OpenAI 兼容端点；向量检索只支持 workers-ai（bge-m3）和 OpenAI 兼容（`/embeddings`），其余自动降级为纯关键词。
- 面板 AI 设置的出厂默认值（provider=workers-ai、BaseURL=局域网网关 `/v1`）没有 `/ai/run/`，这里按 OpenAI 兼容地址处理（`{base}/chat/completions`，model 用设置里的值）。
- 未在真实 Workers AI / Gemma 上跑；模型行为只用假模型测过。新闻直出在冒烟测试里连过真实 Google News（约 1 秒）。
- 回收站恢复只针对回收站里有记录的站（比 CF 版严一点）；超过 30 天记录被清掉后要从数据库手动恢复。
- 后台管家在路由注册时启动（启动 2 分钟后第一次，之后每 30 分钟），每片 14 个链接、3 条描述，与 CF 版一致。
- 列举直出的排序跟 CF 版一样按命中强度（域名+描述 > 只有域名），所以 Youtube 可能排在 Netflix 后面。
