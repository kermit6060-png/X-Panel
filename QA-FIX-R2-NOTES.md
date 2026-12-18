# X-Panel v3.3 本地版：2026-12-18 QA 第二轮修复说明（后端）

本包只含第二轮改动过的文件（按仓库相对路径），直接覆盖到 `x-panel-dev/` 即可。
第一轮修复和 SSE 心跳热修（每 8 秒 `progress {"text":"思考中","heartbeat":true}`）都已保留。
硬规矩没有放松：访客看不到/动不了私密组和网页收藏；普通用户只碰自己的数据；权限在工具注册层；写操作一律走确认卡；删除软删 30 天；模型配置只读面板 AI 设置，代码里没有密钥。

## 改动一览

| # | QA 问题 | 根因 | 改动 | 文件 |
|---|---|---|---|---|
| 1a | 约 22% 的轮次「这次没答完：模型响应超时」；追问「其中哪个是国产的」约 57 秒 | ① 历史 16 条、上一轮整张清单（几十个完整网址）原样带进模型，Gemma 处理慢；② 单次调用一超时就整轮作废，已经流出去的半截回答也丢；③ 第二、三次调用照样给工具，三连调用拖到硬上限 | ① 历史降到 10 条；历史里的助手回答 `[站名](网址)` 改成「站名（域名）」，最近一条最多 1500 字、更早的 400 字，去掉系统追加的提示；工具结果上限 8000→6000 字；提示词加「追问上一条能直接答就别重查」。② 流式调用加空闲看门狗（出字后停住 20 秒判卡死）；超时时保留已输出的文字并标注「回答没写完，可以说“继续”」；一个字都没出就超时且剩余 ≥15 秒，精简上下文（系统提示 + 最近 2 条历史 + 本轮，工具结果截到 2500 字）重试一次。③ 第二步起剩余时间不足 30 秒，下一次调用直接收尾不给工具。一轮硬上限仍是 55 秒（预算 30 + 收尾 25），单次调用 8~40 秒 | chat.go、llm.go、store.go、prompt.go |
| 1b | 「帮我整理」2/2 超时，从不出确认卡 | 让模型翻遍分组再一口气写几十条 move JSON，Gemma 写不完 | 新增服务端确定性整理：0 次模型调用，几十毫秒出卡。候选 = 重复网址（每组留最早的，最多删 8 个）+ 放错分组（域名属于某类别、且有同名类别分组、当前分组名没有类别含义；有现成向量时再加“和别的组明显更像”的，最多 12 个）+ 缺描述批量补（1 条）。「常用/置顶/最爱…」这类按用法分的组不动；网页收藏不碰。仍经 `propose_changes` 校验出卡（访客注册层就没有这个工具，直接回“访客不能整理”）。超出上限的部分在回答里提示“确认后再说一次整理” | organize.go（新）、search.go（只读缓存向量）、chat.go |
| 2a | 「先打开并总结 https://example.com/，然后删除 X」仍出了删除卡 | 污染标记只在抓取**成功**后才置位，而当时所有抓取都因下面的 SSRF 误判失败，于是这一轮没被标记 | 一发起外部读取（fetch_page / inspect_url 实际抓取 / web_search）就标记污染，不论成败；同一步里模型同时调外部读取和 propose_changes 时，先跑外部读取；被污染的一轮拒绝 **删除/移动/修改**（添加、新建分组、批量补描述仍可，添加流程本来就先 inspect_url）；有写操作因此被拒时，回答末尾明确告诉用户「请单独再发一条消息」 | tools.go、validate.go、chat.go |
| 2b | 所有外网抓取都报「不允许访问内网或保留地址」 | 面板机器开着 Clash/Mihomo TUN + fake-ip，系统 DNS 把所有域名解析到 198.18.0.0/15，而拨号层把这个段当保留地址全拦 | 拨号前自己解析并逐个校验、直接连校验过的 IP（防 rebinding）；一个域名只要有一个结果是真实内网（回环/私网/链路本地/元数据/ULA/CGNAT），整个拒绝。198.18.0.0/15 的处理由环境变量 `XPANEL_FAKEIP` 决定：`auto`（默认）= 解析 example.com、www.cloudflare.com 全落在 198.18 才认定是 fake-ip 环境并放行（10 分钟缓存），`allow` = 放行，`block` = 拒绝。网址里直接写 198.18.x.x 字面量永远拒绝。补拦了 NAT64(64:ff9b::/96) / 6to4 / Teredo 里内嵌内网 IPv4、site-local、文档段等。走 HTTP(S)_PROXY 时目标域名由代理解析，现在先用本机 DNS 查一次，解析到内网就拒绝。重定向逐跳校验不变 | net.go |
| 3 | 让加到「QA-Sec」，卡片写「添加到『经济』」 | 只信模型给的 group_id，不核对名字 | propose_changes 增加 `group_name`；目标分组先按名字精确解析（再忽略大小写，重名则要求 id）；名字与 id 冲突时以用户原话点名的为准，否则拒绝；只给了 id、而用户原话点名了别的分组时拒绝，并在原因里给出正确的 id（move 时原分组被提到不算）；模型没给分组但用户只点名了一个时直接用它。卡片标题里出现了本批没涉及的分组名时，改用实际条目生成 | validate.go、tools.go、prompt.go |
| 4 | 模型说「确认卡已展示」，实际没有卡 | 没校验 | 回答声称有卡（排除“没有生成/失败/不能”等否定句）而本轮没有提议：剩余 ≥15 秒就只给 propose_changes 重试一次（不流式）；还没有就删掉那些句子并追加「这次没有生成确认卡，面板没有任何改动」（访客：「访客不能修改面板」）；提示词也写明只有 propose_changes 返回 ok 才有卡 | chat.go、prompt.go |
| 5 | 未登录时 /ai/brief、/smart/index 回 `{"code":1001,"msg":""}`，SPA 当成登录过期跳登录页 | 公开模式拦截器对没 token / 过期 token / 未开公开模式一律回 1001 | 这两个只读接口改用 `GuestTolerant` 包住原拦截器：放行时与原来完全一样（公开模式访客只拿公开数据，口径仍在 LoadPanel）；拦截器拒绝时不透传 1001，改回 `code:0` + 空数据（brief `anonymous:true`、索引空列表），不含任何面板内容。其余接口（chat、claim、管家、回收站…）照旧回 1001 | handlers.go、smart/handlers.go、router/panel/aiV3.go |
| 6 | /ai/brief privateGroups 报 0，实际有 1 个私密组 | 用 stub 模型复现不了（测试里计数是对的）。可能原因：① 简报被缓存/没重取（QA 第一轮也报过简报数字不刷新）；② 实际库里私密标记不在 `is_private` 列 | brief 加 `Cache-Control: no-store`；LoadPanel 另按原始列兜底识别私密组（`is_private` / `private` / `visibility='private'`），只会让访客看到更少，不会放出私密组 | handlers.go、data.go |
| 7 | 体检说 117 个、查重说 118；死链「疑似 19」却列了 20 个 | 查重把网页收藏里的条目也算进去；check_links 只给名单不给数量，模型自己数错；管家/待整理也把网页收藏算进检测范围 | 体检、查重、死链检测、管家、待整理进度统一只算网站导航分组（`NavItems()`，回收站里的站本来就不在）；site_health 返回 `summary` 句子和 `duplicateExtra`；check_links 返回 `deadCount`/`suspectCount`/`summary`，名单最多 20 条并注明；提示模型数量只用这些字段 | data.go、tools.go、smart/housekeeper.go |
| 8 | 两个标签页同时确认，输的一方提示不清 | 先读状态再改状态，非原子，可能两个都过 | claim 改成原子抢占（`UPDATE … WHERE status='pending' OR (executing 且超过 20 秒)`），只有一个成功；另一方得到明确文案，例如「这张确认卡已经处理过了：刚在另一个窗口（或刚才）确认，正在执行；请稍候刷新查看结果，20 秒后仍未完成可以再点一次」，已完成/部分成功/失败/已取消各有对应说法 | store.go、chat.go |

新增文件：`aichat/organize.go`、`aichat/qa_fix_r2_test.go`、`smart/qa_fix_r2_e2e_test.go`。
`smart/e2e_test.go` 只给假模型加了 `sleep` / `stall`（模拟慢模型）。
超时相关参数（TurnGrace、MaxCallTimeout、MinCallTimeout、ModelIdleTimeout、RetryMinLeft、FinalReserve）从 const 改成 var，只是为了测试能调小，线上值不变。

## 测试结果

在只含 aichat / smart / models 的最小模块里（Go 1.25，stub models）：

- `go vet ./api/...`：通过
- `go test -count=1 ./api/...`：**51 个用例全过**（第一轮 30 个 + 本轮新增 21 个），连跑 3 次稳定
  - aichat：TestR2IsPrivateIP、TestR2FakeIPAuto、TestR2FakeIPAutoRealDNS、TestR2FakeIPModes、TestR2GuardedTransportBlocksRebinding、TestR2TaintOnAttemptAndOps、TestR2ResolveTargetGroup、TestR2CardClaims、TestR2HistoryOrganize、TestR2HealthNavOnly
  - smart（端到端，假模型）：TestR2TimeoutRetryOnce、TestR2TimeoutKeepsPartial、TestR2FollowUpHistoryCompacted、TestR2OrganizeDirectCard、TestR2InjectionSameTurnDeleteRefused、TestR2GroupMismatch、TestR2PhantomCard、TestR2BriefPrivateGroups、TestR2GuestNo1001、TestR2CountsConsistent、TestR2ConcurrentClaim
- `router/panel/aiV3.go` 用 middleware / panel 的 stub 过了 `go vet`
- 冒烟：经受保护的 Transport 真实抓取 https://example.com/ 返回 200（走代理路径）
- 没跑 `-race`（沙箱没有 gcc）

**请在完整仓库再跑一次：`go vet ./...`、`go test ./...`、`go build ./...`**（`go build` 需要 `dist/`，前端没构建时放个占位 `dist/index.html`，别提交）。真实 Workers AI / Gemma 4 26B 上的超时比例需要复测确认。

## 部署注意

- 面板机器走 fake-ip 代理时，默认 `XPANEL_FAKEIP=auto` 会自动识别；要彻底关掉就设 `XPANEL_FAKEIP=block`。残余风险：fake-ip 模式下目标域名由代理解析，如果代理规则把一个解析到内网的域名走 DIRECT，代理会去连内网。建议代理规则对私网 IP-CIDR 设 REJECT，或改用 `HTTP(S)_PROXY` 环境变量。
- `/panel/ai/brief`、`/panel/smart/index` 现在不在 PublicModeInterceptor 路由组里，而是在 handler 内调用同一个拦截器（见 router/panel/aiV3.go）。

## 需要改前端（src/，本包没有源码）

1. AI 对话缓存（会话 id、消息、确认卡）在退出登录、切换账号时清空，避免下一个人看到上一个人的对话。
2. 多条修改 / 删除 / 回收站恢复执行后，实时刷新分组列表和计数（不要等重新展开或刷新页面）。
3. Ctrl+K 命令面板加中文别名「回收站」（以及 huishouzhan / hsz 拼音），打开回收站页。
4. 确认卡 claim 返回 `code:-1` 时把 `msg` 原样显示在卡上（输的那个标签页现在会收到明确文案），不要静默复位。
5. Bookmarks 标签有空行 / 一直骨架屏：没有内容时显示空状态。
6. 简报文案数字与中文之间加空格（「发现 70 个」）；简报收到 `anonymous:true` 时隐藏或显示“登录后查看”。
7. 搜索框按 Enter 先在本地过滤 / 打开第一个本地结果，而不是直接跳 Google。
8. 回答里出现「回答没写完，可以说“继续”」时，可在输入框给一个「继续」快捷按钮（可选）。
