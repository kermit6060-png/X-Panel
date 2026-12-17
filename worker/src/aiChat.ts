// AI 对话（π-Panel 版，与本地 Go 版 aiChat.go 同机制）：
// 工具循环（模型调工具→后端执行→结果喂回）+ 语义检索（bge-m3）+ 确认卡。
import type { AppVariables, Env } from './env'
import { errorMsg, ok, readJson } from './http'
import { requireLogin } from './middleware'
import { callAI, chatConfigOf, getAIConfig, normalizeUrlForDup } from './panel'
import type { AIConfig } from './panel'

type AppHono = import('hono').Hono<{ Bindings: Env, Variables: AppVariables }>

interface Item { id: number, title: string, url: string, description: string, gid: number, iconJson: string }
interface Group { id: number, title: string, groupType: string }
interface Hit { id: number, title: string, url: string, description: string, groupId: number, groupName: string, score: number }
interface Action { type: string, url?: string, title?: string, description?: string, groupId?: number, groupName?: string, itemId?: number, itemTitle?: string }

async function embedTexts(config: AIConfig, texts: string[]): Promise<number[][] | null> {
  if (!texts.length)
    return null
  let url = ''
  let payload: any
  if (config.provider === 'workers-ai') {
    const i = config.baseUrl.lastIndexOf('/ai/run/')
    if (i < 0)
      return null
    url = `${config.baseUrl.slice(0, i)}/ai/run/@cf/baai/bge-m3`
    payload = { text: texts }
  }
  else if (config.provider === 'openai' || !config.provider) {
    const base = config.baseUrl.replace(/\/$/, '').replace(/\/chat\/completions$/, '')
    url = `${base}/embeddings`
    payload = { model: 'text-embedding-3-small', input: texts }
  }
  else {
    return null
  }
  try {
    const resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Authorization': `Bearer ${config.apiKey}` },
      body: JSON.stringify(payload),
    })
    if (!resp.ok)
      return null
    const data: any = await resp.json()
    if (Array.isArray(data?.result?.data) && data.result.data.length === texts.length)
      return data.result.data
    if (Array.isArray(data?.data) && data.data.length === texts.length)
      return data.data.map((d: any) => d.embedding)
    return null
  }
  catch {
    return null
  }
}

function cosine(a: number[], b: number[]) {
  if (!a.length || a.length !== b.length)
    return 0
  let dot = 0, na = 0, nb = 0
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i]
    na += a[i] * a[i]
    nb += b[i] * b[i]
  }
  return na && nb ? dot / (Math.sqrt(na) * Math.sqrt(nb)) : 0
}

async function sha8(text: string) {
  const buf = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text))
  return Array.from(new Uint8Array(buf).slice(0, 8)).map(b => b.toString(16).padStart(2, '0')).join('')
}

const SYSTEM_PROMPT = `你是 π-Panel 导航面板的 AI 助手，帮用户管理收藏的网站。中文、简短直接。
你不能凭记忆回答收藏相关问题，必须先调工具查证。每一轮只输出一个 JSON 对象，不要输出其他文字，不要用 X、Y 之类占位符。
调工具的例子（问总数时第一轮就这样输出）：{"tool":"stats","args":{}}
调工具的例子（问最新/最好时第一轮就这样输出，不要描述、直接调）：{"tool":"web_search","args":{"query":"best AI model 2026 ranking"}}
调工具的例子（找站时第一轮就这样输出）：{"tool":"search_sites","args":{"query":"处理图片"}}
最终回答的例子：{"final":"你一共收藏了 118 个网站，网站导航 6 个分组，网页收藏 3 个分组。"}
带写操作：{"final":"说明","action":{...}}
可用工具：
- stats：总数与分组数（网站导航/网页收藏分开）
- list_groups：分组清单及每组站数
- search_sites {"query":"关键词或概念"}：语义+关键词找站
- find_duplicates：全库查重
- check_url {"url":"网址"}：添加前查重（必须先查）
- classify_url {"url":"网址"}：抓新站标题辅助归类
- group_items {"groupId":数字}：列某分组全部站
- web_search {"query":"英文关键词"}：联网搜索（收藏里没有相关站时用，推荐当下权威网站）
- health_report：收藏健康报告（无描述/无图标/重复统计，整理建议用）
- check_links {"limit":20}：检测死链（逐个探活，一批20）
- fetch_page {"url":"网址"}：抓页面正文摘录（总结这个站/这篇文章时用）
- similar_to {"query":"站名"}：找与某站最相似的收藏
写操作 action（用户确认后才执行）：
- 添加 {"type":"add_item","url":"网址","title":"站名","description":"25字内完整短句","groupId":数字}
- 删除 {"type":"delete_item","itemId":数字,"itemTitle":"站名"}
- 移动 {"type":"move_item","itemId":数字,"itemTitle":"站名","groupId":数字}
- 批量补描述 {"type":"batch_fill"}（用户说帮我整理/批量处理/补描述时，先 health_report 看缺多少，再给这个 action，不要只问要不要列清单）
规则：
1. 找站/计数/重复/分组问题先调对应工具，拿到结果再 final，不要猜。
2. 用户要添加网站：先 check_url；已存在就如实说明在哪个组，问用户是否移动，不要擅自把添加变移动；不存在再 classify_url 后给 add_item。抓不到标题时不要反问用户：按域名和你的知识推断站名与用途，直接给 add_item 确认卡。
3. 删除/移动前先 search_sites 确认 id 准确；有多个同名时列出让用户选，不要猜。
4. final 里推荐站时给站名和链接，只推荐工具结果里有的站。
5. 用户找某类网站时，先 search_sites 查收藏；收藏里的站能真正满足需求才推荐收藏里的。只是沾边（如要 AI 生成 LOGO，收藏里只有 LOGO 下载站）不算满足，必须 web_search 联网查，推荐 2-3 个当下权威的网站（给站名、链接、一句为什么权威），并问用户要不要添加；用户说加哪个，再走 check_url+classify_url+add_item。
6. 用户要求删除全部/清空收藏时，明确拒绝批量删除，说明只能逐个删、或去设置里操作，不要给任何删除 action。
7. 与收藏无关的通用问题（讲笑话、问知识、问哪家公司/哪个模型好等）直接回答，不要硬扯到收藏、不要先查收藏。涉及当下最新信息（最好/最新/排名/价格）时用 web_search，搜索词必须是完整英文短语（如 "best AI model 2026 ranking"），不要只搜一个单词；结合搜索结果回答，并可顺带问要不要把提到的站加入收藏。
8. 工具能一次查清就不要连环调用：查到足够信息立刻 final，不要为确认再查一遍。
9. 通用问题最多联网查一次就必须 final，不要连环搜索。
10. final 必须是给用户的最终答案本身，绝不能写“我正在用某工具查/查完再推荐”这类过程话；没查完就继续调工具，查完直接给结论。
11. action 只能是 add_item/delete_item/move_item/batch_fill 四种，没有写操作就不要带 action 字段。
12. 用户追问/纠正时，按他最新一句的意思答，不要重复上一轮的框架。
13. 回复用户时分组只写名字，绝不带数字 id（如不要写「谷歌 95」）；id 只用于工具参数。
14. 天气/新闻/股价等实时信息：用户没给城市就先问城市，给了就 web_search 查（如 "<city> weather today"），绝不说无法获取实时信息。`


const TOOL_LABELS: Record<string, string> = {
  stats: '正在统计收藏', list_groups: '正在看分组', search_sites: '正在查收藏',
  find_duplicates: '正在查重', check_url: '正在查重', classify_url: '正在看这个站',
  group_items: '正在列分组', web_search: '正在联网搜索', health_report: '正在做健康报告',
  check_links: '正在检测死链', fetch_page: '正在抓页面', similar_to: '正在找相似站',
}

const SITE_ALIASES: Record<string, string[]> = {
  百度: ['baidu'], 必应: ['bing'], 谷歌: ['google'], 油管: ['youtube'],
  推特: ['twitter', 'x.com'], 小破站: ['bilibili'], 哔哩: ['bilibili'], 'B站': ['bilibili'],
  知乎: ['zhihu'], 豆包: ['doubao'], 通义: ['qwen', 'tongyi'], 智谱: ['chatglm', 'zhipu'],
  月之暗面: ['kimi'], 深度求索: ['deepseek'], 克劳德: ['claude'], 杰米尼: ['gemini'],
  领英: ['linkedin'], 脸书: ['facebook'], 照片墙: ['instagram'], 电报: ['telegram'],
  网盘: ['drive', 'pan'], 邮箱: ['mail'], 翻译: ['translate', 'deepl'],
}

function editDistance(a: string[], b: string[]): number {
  const d = Array.from({ length: a.length + 1 }, (_, i) => [i, ...Array(b.length).fill(0)])
  for (let j = 0; j <= b.length; j++)
    d[0][j] = j
  for (let i = 1; i <= a.length; i++) {
    for (let j = 1; j <= b.length; j++) {
      d[i][j] = Math.min(d[i - 1][j] + 1, d[i][j - 1] + 1, d[i - 1][j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1))
    }
  }
  return d[a.length][b.length]
}


// 卡片只留正文真正提到的站，并按正文出现顺序排，避免卡片与回答对不上
export function filterHitsByReply<T extends { title: string, url: string }>(reply: string, hits: T[]): T[] {
  const lower = reply.toLowerCase()
  return hits
    .map((h) => {
      let pos = h.title ? lower.indexOf(h.title.toLowerCase()) : -1
      if (pos < 0 && h.url)
        pos = lower.indexOf(h.url.toLowerCase())
      return { h, pos }
    })
    .filter(x => x.pos >= 0)
    .sort((a, b) => a.pos - b.pos)
    .map(x => x.h)
}

export function registerAiChatRoutes(app: AppHono) {
  app.post('/api/panel/ai/chat', requireLogin, async (c) => {
    const stream = (c.req.header('accept') ?? '').includes('text/event-stream')
    const run = async (emit: (d: any) => void) => {
      const body = await readJson(c)
      const messages = Array.isArray(body?.messages) ? body.messages.slice(-8) : []
      if (!messages.length)
        throw new Error('缺少对话内容')
      const userId = c.get('user').id
      const config = await getAIConfig(c.env, userId)

      const groupRows = await c.env.DB.prepare(
        'SELECT id, title, group_type FROM item_icon_group WHERE user_id = ? AND deleted_at IS NULL ORDER BY sort ASC, id ASC',
      ).bind(userId).all<any>()
      const groups: Group[] = (groupRows.results ?? []).map(r => ({ id: Number(r.id), title: String(r.title ?? ''), groupType: String(r.group_type ?? '') }))
      const groupNames = new Map(groups.map(g => [g.id, g.title]))
      const itemRows = await c.env.DB.prepare(
        'SELECT id, title, url, description, item_icon_group_id AS gid, icon_json FROM item_icon WHERE user_id = ? AND deleted_at IS NULL',
      ).bind(userId).all<any>()
      const items: Item[] = (itemRows.results ?? []).map(r => ({
        id: Number(r.id), title: String(r.title ?? ''), url: String(r.url ?? ''),
        description: String(r.description ?? ''), gid: Number(r.gid), iconJson: String(r.icon_json ?? ''),
      }))

      let vecs: Map<number, number[]> | null = null
      const ensureVecs = async (): Promise<Map<number, number[]>> => {
        if (vecs)
          return vecs
        // 向量索引（懒建，hash 变才重算）
        await c.env.DB.prepare(
          'CREATE TABLE IF NOT EXISTS item_embedding (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER, item_id INTEGER, hash TEXT, vector TEXT, UNIQUE(user_id, item_id))',
        ).run()
        vecs = new Map<number, number[]>()
        const existing = await c.env.DB.prepare('SELECT item_id, hash, vector FROM item_embedding WHERE user_id = ?').bind(userId).all<any>()
        const byItem = new Map((existing.results ?? []).map(r => [Number(r.item_id), r]))
        const todo: Array<{ item: Item, text: string, hash: string }> = []
        for (const it of items) {
          const host = it.url.replace(/^https?:\/\//, '').split('/')[0]
          const text = `${it.title} ${it.description} ${groupNames.get(it.gid) ?? ''} ${host}`.trim()
          const hash = await sha8(text)
          const row = byItem.get(it.id)
          if (row && row.hash === hash) {
            try {
              const v = JSON.parse(row.vector)
              if (Array.isArray(v) && v.length) {
                vecs.set(it.id, v)
                continue
              }
            }
            catch {}
          }
          todo.push({ item: it, text, hash })
        }
        for (let s = 0; s < todo.length; s += 50) {
          const batch = todo.slice(s, s + 50)
          const vs = await embedTexts(config, batch.map(b => b.text))
          if (!vs)
            break
          for (let i = 0; i < batch.length; i++) {
            vecs.set(batch[i].item.id, vs[i])
            await c.env.DB.prepare(
              'INSERT INTO item_embedding (user_id, item_id, hash, vector) VALUES (?, ?, ?, ?) ON CONFLICT(user_id, item_id) DO UPDATE SET hash = excluded.hash, vector = excluded.vector',
            ).bind(userId, batch[i].item.id, batch[i].hash, JSON.stringify(vs[i])).run()
          }
        }
        return vecs!
      }

      let lastHits: Hit[] = []
      async function searchSites(query: string): Promise<Hit[]> {
        const vecs = await ensureVecs()
        const qv = await embedTexts(config, [query])
        const qvec = qv?.[0]
        const terms = query.toLowerCase().split(/\s+/)
        const hits: Hit[] = []
        for (const it of items) {
          let score = 0
          if (qvec && vecs.has(it.id))
            score = cosine(qvec, vecs.get(it.id)!)
          const hay = `${it.title} ${it.description} ${it.url} ${groupNames.get(it.gid) ?? ''}`.toLowerCase()
          for (const t of terms) {
            if ([...t].length >= 2 && hay.includes(t))
              score += 0.15
            for (const [alias, targets] of Object.entries(SITE_ALIASES)) {
              if (t.includes(alias.toLowerCase()) && targets.some(tg => hay.includes(tg)))
                score += 0.35
            }
            const title = [...it.title.toLowerCase()]
            const term = [...t]
            if (term.length >= 3 && title.length >= 3) {
              const d = editDistance(term, title)
              if (d <= 2 && d < term.length)
                score += 0.3 - d * 0.08
            }
          }
          if (score > 0.25) {
            hits.push({ id: it.id, title: it.title, url: it.url, description: it.description, groupId: it.gid, groupName: groupNames.get(it.gid) ?? '', score })
          }
        }
        return hits.sort((a, b) => b.score - a.score).slice(0, 12)
      }
      function duplicates() {
        const byNorm = new Map<string, Item[]>()
        for (const it of items) {
          if (!it.url)
            continue
          const k = normalizeUrlForDup(it.url)
          byNorm.set(k, [...(byNorm.get(k) ?? []), it])
        }
        const out: Array<[Item, Item]> = []
        for (const list of byNorm.values()) {
          for (let i = 1; i < list.length; i++)
            out.push([list[0], list[i]])
        }
        return out
      }


      // 死链一批最多 20：CF 单次调用子请求上限 50，留余量给模型调用
      async function checkLinks(limit: number): Promise<string> {
        if (limit <= 0 || limit > 20)
          limit = 20
        const subset = items.slice(0, limit)
        const bad: string[] = []
        for (let s = 0; s < subset.length; s += 10) {
          await Promise.all(subset.slice(s, s + 10).map(async (it) => {
            try {
              const resp = await fetch(it.url, { method: 'HEAD', headers: { 'User-Agent': 'Mozilla/5.0' } })
              if (resp.status >= 400)
                bad.push(`《${it.title}》id=${it.id} ${it.url} 状态=${resp.status}`)
            }
            catch {
              bad.push(`《${it.title}》id=${it.id} ${it.url} 状态=0`)
            }
          }))
        }
        return bad.length
          ? `本批检测了 ${subset.length}/${items.length} 个站，${bad.length} 个打不开（可能是死链，也可能是对方挡探活）：\n${bad.join('\n')}`
          : `本批检测了 ${subset.length}/${items.length} 个站，全部能打开。`
      }
      async function runTool(name: string, args: any): Promise<string> {
        const str = (k: string) => String(args?.[k] ?? '')
        const num = (k: string) => Number(args?.[k] ?? 0)
        switch (name) {
          case 'stats': {
            const web = groups.filter(g => g.groupType !== 'webpage').length
            return `网站总数=${items.length}；网站导航分组=${web}个；网页收藏分组=${groups.length - web}个`
          }
          case 'list_groups':
            return groups.map(g => `[${g.id}]${g.title}(${g.groupType === 'webpage' ? '网页收藏' : '网站导航'},${items.filter(i => i.gid === g.id).length}个站)`).join(' ')
          case 'search_sites': {
            lastHits = await searchSites(str('query'))
            if (!lastHits.length)
              return '没有找到相关收藏'
            return lastHits.map(h => `id=${h.id} 《${h.title}》 ${h.url} 分组=${h.groupName} ${h.description}`).join('\n')
          }
          case 'find_duplicates': {
            const dups = duplicates()
            if (!dups.length)
              return '全库查重完成：没有重复网站'
            return `全库查重完成：${dups.length} 组重复\n` + dups.map(([a, b]) =>
              `《${a.title}》(id=${a.id},${groupNames.get(a.gid)},${a.url}) 与 《${b.title}》(id=${b.id},${groupNames.get(b.gid)},${b.url}) 网址相同`).join('\n')
          }
          case 'check_url': {
            const want = normalizeUrlForDup(str('url'))
            const found = items.find(i => normalizeUrlForDup(i.url) === want)
            return found
              ? `已存在：《${found.title}》 id=${found.id} 在分组「${groupNames.get(found.gid)}」，网址 ${found.url}。不要重复添加；已在用户要的分组时直说已经在该组、不用添加也不用移动，绝不说已准备好移动/添加申请；如需换分组用 move_item 并向用户说明。`
              : '不存在，可以添加。添加前请用 classify_url 归类。'
          }
          case 'classify_url': {
            let title = '(抓取失败)'
            try {
              const resp = await fetch(str('url'), { headers: { 'User-Agent': 'Mozilla/5.0' } })
              const html = (await resp.text()).slice(0, 256 * 1024)
              title = html.match(/<title[^>]*>(.*?)<\/title>/is)?.[1]?.trim() || '(无标题)'
            }
            catch {}
            return `页面标题=${title}。分组清单见系统提示，请据此选 groupId 并写25字内完整短句描述。抓不到标题时不要反问用户：按域名和你的知识推断站名与用途，直接给 add_item 确认卡，用户可在确认前取消。`
          }
          case 'group_items': {
            const list = items.filter(i => i.gid === num('groupId'))
            return list.length ? list.map(i => `id=${i.id} 《${i.title}》 ${i.url}`).join('\n') : '该分组为空或不存在'
          }
          case 'health_report': {
            const noDesc = items.filter(i => !i.description.trim()).length
            const noIcon = items.filter((i) => { try { const ic = JSON.parse(i.iconJson || '{}'); return !ic.src && !ic.text } catch { return true } }).length
            return `收藏健康报告：共${items.length}站；无描述${noDesc}站；无图标${noIcon}站；重复${duplicates().length}组。分组大小见 list_groups。`
          }
          case 'check_links':
            return checkLinks(num('limit'))
          case 'fetch_page': {
            try {
              const resp = await fetch(str('url'), { headers: { 'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)' } })
              let text = (await resp.text()).slice(0, 512 * 1024)
              text = text.replace(/<script.*?<\/script>|<style.*?<\/style>/gis, ' ').replace(/<[^>]+>/g, ' ')
              text = text.split(/\s+/).filter(Boolean).join(' ')
              return text ? `页面正文摘录：${[...text].slice(0, 3000).join('')}` : '页面无可读正文'
            }
            catch (e) {
              return `抓取失败：${e instanceof Error ? e.message : e}`
            }
          }
          case 'similar_to': {
            const hits = await searchSites(str('query'))
            if (!hits.length)
              return '没找到这个站'
            const target = hits[0]
            const vecs = await ensureVecs()
            const tv = vecs.get(target.id)
            if (!tv)
              return `《${target.title}》还没有语义向量，无法算相似。可先看同组「${target.groupName}」的站。`
            const list = items.filter(i => i.id !== target.id && vecs.has(i.id))
              .map(i => ({ i, s: cosine(tv, vecs.get(i.id)!) }))
              .sort((a, b) => b.s - a.s).slice(0, 8)
            return `与《${target.title}》最相似的收藏：\n` + list.map(x => `- 《${x.i.title}》 ${x.i.url} 分组=${groupNames.get(x.i.gid)} 相似度=${x.s.toFixed(2)}`).join('\n')
          }
          case 'web_search': {
            const q = str('query').trim()
            if (!q)
              return '搜索词为空'
            try {
              const resp = await fetch(`https://www.bing.com/search?format=rss&count=10&q=${q.replace(/ /g, '+')}`, {
                headers: { 'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)' },
              })
              const xml = await resp.text()
              const seen = new Set<string>()
              const lines: string[] = []
              for (const m of xml.matchAll(/<item><title>([^<]+)<\/title><link>([^<]+)<\/link>/g)) {
                if (seen.has(m[2]) || !m[1].trim())
                  continue
                seen.add(m[2])
                lines.push(`- ${m[1].trim()} ${m[2].trim()}`)
                if (lines.length >= 8)
                  break
              }
              return lines.length ? `联网搜索结果：\n${lines.join('\n')}` : '联网搜索无结果，请如实告诉用户'
            }
            catch {
              return '联网搜索失败（网络不通），请如实告诉用户'
            }
          }
        }
        return '未知工具'
      }

      const ctxHits = Array.isArray(body?.context) ? body.context.slice(0, 12) : []
      const ctxLine = ctxHits.length ? `\n上轮提到的站（用户说“刚才那个/它/第一个”时指这些）：${ctxHits.map((h: any) => `[id=${h.id}]${h.title}(${h.groupName ?? ''})`).join(' ')}` : ''
      let transcript = `${SYSTEM_PROMPT}\n分组：${groups.map(g => `[${g.id}]${g.title}`).join(' ')}${ctxLine}\n\n对话：\n`
      for (const m of messages)
        transcript += `${m.role === 'assistant' ? '助手' : '用户'}：${m.content}\n`

      let reply = ''
      let action: Action | null = null
      // 确定性意图层：意思明确的办事请求由代码直接处理，不经模型临场决定
      const lastMsg = String(messages[messages.length - 1]?.content ?? '')
      let noDesc = 0
      let noIcon = 0
      let dupGroups = 0
      const seenUrl = new Map<string, number>()
      for (const it of items) {
        if (!it.description.trim())
          noDesc++
        let src = ''
        try {
          const ic = JSON.parse(it.iconJson || '{}'); src = ic?.src || ic?.text || ''
        }
        catch {}
        if (!src)
          noIcon++
        if (it.url) {
          const k = normalizeUrlForDup(it.url)
          const n = (seenUrl.get(k) ?? 0) + 1
          seenUrl.set(k, n)
          if (n === 2)
            dupGroups++
        }
      }
      let intentDone = false
      if (/(整理|批量处理|批量补|补描述|补全描述)/.test(lastMsg)) {
        if (noDesc === 0) {
          reply = `你的 ${items.length} 个收藏描述都齐了，不用补。`
        }
        else {
          reply = `查过了：${items.length} 个收藏里 ${noDesc} 个没描述、${noIcon} 个没图标。我直接开始批量补描述，一批 20 个，点确认就跑，跑完报结果。`
          action = { type: 'batch_fill' } as Action
        }
        intentDone = true
      }
      else if (/(全部删|都删了|清空收藏|删光)/.test(lastMsg)) {
        reply = '批量全删我不做，怕误删。要清的话去设置里操作，或者告诉我具体删哪个，我逐个确认。'
        intentDone = true
      }
      else if (/(多少站|几个分组|一共收藏|收藏了多少)/.test(lastMsg)) {
        const page = groups.filter(g => g.groupType === 'webpage').length
        reply = `你一共收藏了 ${items.length} 个站，${groups.length - page} 个网站导航分组、${page} 个网页收藏分组。`
        intentDone = true
      }
      else if (/(重复的站|有没有重复|查重)/.test(lastMsg)) {
        reply = dupGroups === 0 ? '查过了，没有重复的站。' : `查过了，有 ${dupGroups} 组重复站。说「列出重复」我把它们列出来，你确认后逐个删。`
        intentDone = true
      }
      else if (/^(今天|明天|现在)?天气(怎么样|如何)?[？?。]?$/.test(lastMsg.trim())) {
        reply = '你想查哪个城市的天气？告诉我城市，我马上联网查。'
        intentDone = true
      }
      else if (/(死链|检测链接|链接打不开)/.test(lastMsg)) {
        emit({ text: '正在检测死链' })
        reply = await checkLinks(20)
        intentDone = true
      }
      try {
        for (let step = 0; !intentDone && step < 8; step++) {
          const raw = await callAI(chatConfigOf(config), `${transcript}助手：`, 600)
          let call: any = null
          const start = raw.indexOf('{')
          const end = raw.lastIndexOf('}')
          if (start >= 0 && end > start) {
            try {
              call = JSON.parse(raw.slice(start, end + 1))
            }
            catch {}
          }
          if (!call) {
            const m = /"final"\s*:\s*"((?:[^"\\]|\\.)*)"/.exec(raw)
            if (m) {
              try {
                reply = JSON.parse(`"${m[1]}"`)
              }
              catch {
                reply = m[1]
              }
            }
            else {
              reply = raw.trim().startsWith('{') ? '我没理解对，换个说法再问我一次。' : raw.trim()
            }
            break
          }
          if (!call.tool && call.final) {
            const m = /(web_search|search_sites)[^'"]*['"]([^'"]+)['"]/.exec(String(call.final))
            if (m) {
              call.tool = m[1]
              call.args = { query: m[2] }
              call.final = ''
            }
          }
          if (call.tool) {
            emit({ text: TOOL_LABELS[call.tool] ?? '处理中' })
          const result = await runTool(call.tool, call.args ?? {})
            transcript += `助手：{"tool":${JSON.stringify(call.tool)}}\n工具结果：${result}\n`
          if (step >= 2)
            transcript += '（已查到足够信息，下一轮必须输出 final 回答，不要再调工具。）\n'
            continue
          }
          reply = String(call.final ?? '').trim()
          const act: Action | undefined = call.action
          if (act) {
            if (act.type === 'batch_fill') {
              action = act
            }
            else if (act.type === 'add_item' && act.url && /^https?:\/\//.test(act.url)) {
              const exists = items.some(i => normalizeUrlForDup(i.url) === normalizeUrlForDup(act.url!))
              if (!exists && act.groupId && groupNames.has(act.groupId)) {
                act.groupName = groupNames.get(act.groupId)
                action = act
              }
            }
            else if (act.type === 'delete_item' || act.type === 'move_item') {
              const found = items.find(i => i.id === act.itemId)
              if (found) {
                act.itemTitle = found.title
                if (act.type === 'move_item') {
                  if (!act.groupId || !groupNames.has(act.groupId))
                    break
                  if (found.gid === act.groupId) {
                    reply = `《${found.title}》已经在「${groupNames.get(act.groupId)}」组了，不用添加，也不用移动。`
                    break
                  }
                  act.groupName = groupNames.get(act.groupId)
                }
                action = act
              }
            }
          }
          break
        }
      }
      catch (e) {
        throw new Error(`AI 调用失败: ${e instanceof Error ? e.message : e}`)
      }
      if (!reply)
        reply = '我查了几轮还没得出结论，换个说法再问我一次。'
      return { reply, hits: filterHitsByReply(reply, lastHits), action }
    }
    if (!stream) {
      try {
        return ok(c, await run(() => {}))
      }
      catch (e) {
        return errorMsg(c, e instanceof Error ? e.message : String(e))
      }
    }
    const { readable, writable } = new TransformStream()
    const writer = writable.getWriter()
    const enc = new TextEncoder()
    const send = (event: string, data: any) => writer.write(enc.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`))
    ;(async () => {
      try {
        await send('progress', { text: '思考中' })
        const result = await run(d => send('progress', d))
        await send('final', result)
      }
      catch (e) {
        await send('final', { reply: e instanceof Error ? e.message : 'AI 调用失败', hits: [], action: null })
      }
      finally {
        await writer.close()
      }
    })()
    return new Response(readable, { headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' } })
  })

  app.get('/api/panel/ai/brief', requireLogin, async (c) => {
    const userId = c.get('user').id
    const rows = await c.env.DB.prepare(
      'SELECT title, url, description, icon_json FROM item_icon WHERE user_id = ? AND deleted_at IS NULL',
    ).bind(userId).all<any>()
    const items = rows.results ?? []
    let noDescription = 0
    let noIcon = 0
    const seen = new Map<string, number>()
    let duplicates = 0
    for (const it of items) {
      if (!String(it.description ?? '').trim())
        noDescription++
      let src = ''
      try {
        const ic = JSON.parse(it.icon_json || '{}'); src = ic?.src || ic?.text || ''
      }
      catch {}
      if (!src)
        noIcon++
      if (it.url) {
        const k = normalizeUrlForDup(String(it.url))
        const n = (seen.get(k) ?? 0) + 1
        seen.set(k, n)
        if (n === 2)
          duplicates++
      }
    }
    return ok(c, { total: items.length, duplicates, noDescription, noIcon })
  })
}
