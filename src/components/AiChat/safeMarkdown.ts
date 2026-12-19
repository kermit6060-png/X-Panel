// 极简安全 Markdown：先整体转义（含引号），再加有限格式。
// 支持：段落、换行、**粗体**、`代码`、```代码块```、- / 1. 列表、# 标题、[文字](http链接)、裸链接、| 表格 |（v3.4）。
// 不支持任何原始 HTML，链接只放行 http/https。

function esc(s: string) {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')
}

/** 链接去重用的归一化：忽略协议、www.、大小写的域名、末尾斜杠和 # 锚点 */
export function normalizeUrlKey(url: string): string {
  const u = String(url || '').trim().replace(/#.*$/, '')
  const m = /^(?:https?:)?\/\/([^/?#]+)(.*)$/i.exec(u)
  if (!m)
    return u.replace(/\/+$/, '').toLowerCase()
  const host = m[1].toLowerCase().replace(/^www\./, '')
  const rest = m[2].replace(/\/+$/, '').replace(/\/+(\?)/, '$1')
  return `${host}${rest}`
}

/** 站点命中列表按网址去重（同一网址收藏了两次也只显示一行），保留先出现的 */
export function dedupeSitesByUrl<T extends { id?: number, url?: string }>(list: T[]): T[] {
  const seen = new Set<string>()
  const out: T[] = []
  for (const x of list || []) {
    const k = x?.url ? `u:${normalizeUrlKey(x.url)}` : `i:${x?.id}`
    if (seen.has(k))
      continue
    seen.add(k)
    out.push(x)
  }
  return out
}

const LINK_ATTR = 'target="_blank" rel="noopener noreferrer nofollow" class="ai-md-link"'

function inline(src: string): string {
  const slots: string[] = []
  const hold = (html: string) => `\u0000${slots.push(html) - 1}\u0000`
  // 同一行里同一个网址只渲染一次：模型常写成「[站名](网址) 网址」或「[站名](网址)（网址）」
  const linked = new Set<string>()
  let s = src
  // 行内代码最先处理，里面不再解析
  s = s.replace(/`([^`\n]+)`/g, (_, code) => hold(`<code>${esc(code)}</code>`))
  // [文字](链接)
  // 模型偶尔写成 [文字]( 链接 ) 或全角括号，一并兼容
  s = s.replace(/\[([^\]\n]{1,200})\]\s*[(（]\s*(https?:\/\/[^\s)）]+)\s*[)）]/g, (_, text, url) => {
    linked.add(normalizeUrlKey(url))
    return hold(`<a href="${esc(url)}" ${LINK_ATTR}>${esc(text)}</a>`)
  })
  // 裸链接
  s = s.replace(/https?:\/\/[^\s<>"'，。；、）)\]】]+/g, (url) => {
    const trimmed = url.replace(/[.,;:!?]+$/, '')
    const key = normalizeUrlKey(trimmed)
    if (linked.has(key))
      return `\u0001${url.slice(trimmed.length)}`
    return hold(`<a href="${esc(trimmed)}" ${LINK_ATTR}>${esc(trimmed)}</a>`) + url.slice(trimmed.length)
  })
  // 去掉重复网址留下的空括号 / 多余分隔符
  // eslint-disable-next-line no-control-regex
  s = s.replace(/\s*[(（]\s*\u0001\s*[)）]/g, '').replace(/\s*[-–—:：|]?\s*\u0001/g, '')
  s = esc(s)
  s = s.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
  // 落单的 **（流式中途或模型写错）不显示
  s = s.replace(/\*\*/g, '')
  // eslint-disable-next-line no-control-regex
  return s.replace(/\u0000(\d+)\u0000/g, (_, i) => slots[Number(i)])
}

const TABLE_SEP = /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?\s*$/
const TABLE_SEP_INLINE = /\|(\s*:?-{3,}:?\s*\|){2,}/

function splitRow(line: string): string[] {
  let t = line.trim()
  if (t.startsWith('|'))
    t = t.slice(1)
  if (t.endsWith('|'))
    t = t.slice(0, -1)
  return t.split('|').map(c => c.trim())
}

/** 模型偶尔把整张表写在一行里：「| a | b | |---|---| | 1 | 2 |」→ 按分隔行的列数拆回多行 */
export function unfoldInlineTable(line: string): string[] {
  if (!TABLE_SEP_INLINE.test(line) || TABLE_SEP.test(line))
    return [line]
  const cells = splitRow(line)
  const sepStart = cells.findIndex(c => /^:?-{3,}:?$/.test(c))
  if (sepStart <= 0)
    return [line]
  let n = 0
  while (sepStart + n < cells.length && /^:?-{3,}:?$/.test(cells[sepStart + n]))
    n++
  // 表头前面的单元格应正好是 n 个（再加一个行间空单元）
  const head = cells.slice(0, sepStart).filter((c, i, a) => !(c === '' && i === a.length - 1))
  if (n < 2 || head.length !== n)
    return [line]
  const rows: string[][] = [head, cells.slice(sepStart, sepStart + n)]
  let i = sepStart + n
  while (i < cells.length) {
    if (cells[i] === '') {
      i++
      continue
    }
    rows.push(cells.slice(i, i + n))
    i += n
  }
  return rows.map(r => `| ${r.join(' | ')} |`)
}

function renderTable(rows: string[]): string {
  const head = splitRow(rows[0])
  const body = rows.slice(2).map(splitRow)
  const n = head.length
  const th = head.map(c => `<th>${inline(c)}</th>`).join('')
  const trs = body.map((r) => {
    const cells = Array.from({ length: n }, (_, k) => r[k] ?? '')
    return `<tr>${cells.map(c => `<td>${inline(c)}</td>`).join('')}</tr>`
  }).join('')
  return `<div class="ai-md-table"><table><thead><tr>${th}</tr></thead><tbody>${trs}</tbody></table></div>`
}

/**
 * v3.5 #7/#8/#31：被截断的链接。
 * - stripDanglingLinks：回答结束（或连接中断）后，去掉没闭合的「[文字](网址半截」「[文字](」「[文字」，只留文字；
 *   行中间「[文字](」后面不是网址的也去掉链接语法。和服务端 CloseDanglingLinks 规则一致。
 * - holdStreamingTail：流式过程中，最后一行里还没写完的链接 / 裸网址先不做成链接（原来「[Perplexity](https://www.per」
 *   会被渲染成指向 https://www.per/ 的假链接，「qa-example.test」写到一半会变成 https://qa-example/）。
 */
export function stripDanglingLinks(md: string): string {
  return String(md ?? '').split('\n').map((line) => {
    let l = line.replace(/\[([^\]\n]{0,200})\]\s*[(（]\s*[^)）\s]*\s*$/, '$1').replace(/\[([^\]\n]{0,200})$/, '$1')
    l = l.replace(/\[([^\]\n]{1,200})\]\s*[(（]\s*(?!https?:\/\/)[)）]?/gi, '$1')
    return l
  }).join('\n')
}

const TAIL_LINK = /\[[^\]\n]{0,200}(?:\]\s*[(（]?\s*[^)）\s]*)?$/
const TAIL_URL = /https?:\/\/[^\s<>"'，。；、）)\]】]*$/

/** 流式中：把最后一行末尾未完成的链接/网址拆出来，作为纯文本显示 */
export function splitStreamingTail(md: string): { body: string, tail: string } {
  const s = String(md ?? '')
  const m = TAIL_LINK.exec(s) || TAIL_URL.exec(s)
  if (!m || m.index === undefined)
    return { body: s, tail: '' }
  return { body: s.slice(0, m.index), tail: s.slice(m.index) }
}

export interface RenderOptions {
  /** 还在流式输出：末尾没写完的链接 / 网址先按纯文本显示 */
  streaming?: boolean
}

export function renderMarkdown(md: string, opts: RenderOptions = {}): string {
  if (opts.streaming) {
    const { body, tail } = splitStreamingTail(String(md ?? ''))
    if (tail) {
      const html = renderMarkdown(body)
      const t = esc(tail)
      // 接在最后一段末尾显示（不单独成段），纯文本、不可点击
      if (html.endsWith('</p>'))
        return `${html.slice(0, -4)}${t}</p>`
      if (html.endsWith('</li></ul>') || html.endsWith('</li></ol>'))
        return `${html.slice(0, -10)}${t}${html.slice(-10)}`
      return `${html}<p>${t}</p>`
    }
  }
  const lines = String(md ?? '').replace(/\r\n?/g, '\n').split('\n').flatMap(unfoldInlineTable)
  const out: string[] = []
  let para: string[] = []
  let list: { type: 'ul' | 'ol', items: string[] } | null = null
  const flushPara = () => {
    if (para.length)
      out.push(`<p>${para.map(inline).join('<br>')}</p>`)
    para = []
  }
  // 列表里重复的链接行（同一网址的条目出现两次）只保留第一行
  const seenRows = new Set<string>()
  const rowKey = (item: string) => {
    const m = /\[([^\]\n]{1,200})\]\s*[(（]\s*(https?:\/\/[^\s)）]+)\s*[)）]|(https?:\/\/[^\s<>"'，。；、）)\]】]+)/.exec(item)
    const url = m ? (m[2] || m[3] || '').replace(/[.,;:!?]+$/, '') : ''
    return url ? normalizeUrlKey(url) : ''
  }
  const flushList = () => {
    if (list) {
      const items = list.items.filter((i) => {
        const k = rowKey(i)
        if (!k)
          return true
        if (seenRows.has(k))
          return false
        seenRows.add(k)
        return true
      })
      if (items.length)
        out.push(`<${list.type}>${items.map(i => `<li>${inline(i)}</li>`).join('')}</${list.type}>`)
    }
    list = null
  }
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    if (/^\s*```/.test(line)) {
      flushPara()
      flushList()
      const code: string[] = []
      while (++i < lines.length && !/^\s*```/.test(lines[i]))
        code.push(lines[i])
      out.push(`<pre><code>${esc(code.join('\n'))}</code></pre>`)
      continue
    }
    // 表格：表头行 + 分隔行（|---|---|）+ 若干数据行
    if (line.includes('|') && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1]) && splitRow(line).length >= 2) {
      flushPara()
      flushList()
      const rows = [line, lines[i + 1]]
      i += 2
      while (i < lines.length && lines[i].includes('|') && lines[i].trim())
        rows.push(lines[i++])
      i--
      out.push(renderTable(rows))
      continue
    }
    const ul = /^\s*[-*•]\s+(.*)$/.exec(line)
    const ol = /^\s*\d+[.)、]\s+(.*)$/.exec(line)
    if (ul || ol) {
      flushPara()
      const type = ul ? 'ul' : 'ol'
      if (!list || list.type !== type) {
        flushList()
        list = { type, items: [] }
      }
      list.items.push((ul ?? ol)![1])
      continue
    }
    flushList()
    if (!line.trim()) {
      flushPara()
      continue
    }
    if (/^\s*([-*_])\s*\1\s*\1[\s\-*_]*$/.test(line)) {
      // --- 分隔线：不画线，只断段
      flushPara()
      continue
    }
    const h = /^\s*#{1,6}\s+(.*)$/.exec(line)
    if (h) {
      flushPara()
      out.push(`<p class="ai-md-h"><strong>${inline(h[1])}</strong></p>`)
      continue
    }
    para.push(line)
  }
  flushPara()
  flushList()
  return out.join('')
}
