// 命令面板本地搜索：标题 / 拼音全拼 / 首字母 / 别名 / 域名 / 描述 / 分组，按键即出，不发请求。
// v3.4：拼音改用内置轻量表（@/utils/pinyin），不再依赖未安装的 pinyin-pro；分组名、描述的拼音也进索引
import { pinyinOf, pinyinWords, toSimplified } from '@/utils/pinyin'

/** w = 1 表示网页收藏（阅读记录），排在网站导航后面 */
export interface IndexItem { id: number, t: string, u: string, d: string, g: number, i: string, f: number, w?: number }
export interface Doc {
  item: IndexItem
  title: string
  py: string // 全拼，无空格
  pyWords: string[] // 每个字的拼音
  initials: string
  latinInitials: string // 英文标题按单词/驼峰取首字母：YouTube → yt，Google Drive → gd
  hostLabels: string[] // 域名按点拆开：cn.nytimes.com → cn / nytimes / com
  host: string
  desc: string
  group: string
  groupPy: string // 分组名全拼（「视频资讯」→ shipinzixun）
  groupInitials: string // 分组名首字母（spzx）
  descPy: string // 描述全拼（只用于 ≥3 个字母的查询）
}

const HAN = /[\u4E00-\u9FFF]/

const GENERIC_SUB = new Set(['blog', 'm', 'app', 'apps', 'mobile', 'web', 'cn', 'en', 'zh', 'docs', 'help', 'support', 'mail', 'my', 'api', 'static', 'cdn', 'edition', 'www2'])

function hostOf(url: string) {
  try {
    return new URL(url).hostname.replace(/^www\./, '')
  }
  catch {
    return ''
  }
}

export function buildDocs(items: IndexItem[], groupNames: Map<number, string>): Doc[] {
  return items.map((item) => {
    const title = item.t.toLowerCase()
    let pyWords: string[] = []
    if (HAN.test(item.t))
      pyWords = pinyinWords(item.t)
    const gname = groupNames.get(item.g) ?? ''
    const gpy = HAN.test(gname) ? pinyinOf(gname) : { full: '', initials: '' }
    return {
      item,
      title,
      py: pyWords.join(''),
      pyWords,
      initials: pyWords.map(w => w[0] ?? '').join(''),
      latinInitials: latinInitialsOf(item.t),
      // 去掉 blog./m./app. 这类通用子域，blog.csdn.net 不该被 bl 命中
      hostLabels: hostOf(item.u).split('.').filter(Boolean).filter((l, i, a) => !(i === 0 && a.length > 2 && GENERIC_SUB.has(l))),
      host: hostOf(item.u),
      desc: toSimplified(item.d).toLowerCase(),
      group: toSimplified(gname).toLowerCase(),
      groupPy: gpy.full,
      groupInitials: gpy.initials,
      descPy: HAN.test(item.d) ? pinyinOf(item.d).full : '',
    }
  })
}

function latinInitialsOf(title: string) {
  const words = title.replace(/([a-z])([A-Z])/g, '$1 $2').split(/[^A-Za-z0-9]+/).filter(Boolean)
  return words.length >= 2 ? words.map(w => w[0]).join('').toLowerCase() : ''
}

/** 词首匹配：短查询只认词的开头，避免 yt 命中 nytimes */
function wordStart(hay: string, term: string) {
  if (hay.startsWith(term))
    return true
  const i = hay.indexOf(term)
  if (i < 0)
    return false
  for (let j = i; j >= 0; j = hay.indexOf(term, j + 1)) {
    const prev = hay[j - 1]
    if (!prev || /[\s\-_.·|/:：（(【\[]/.test(prev) || HAN.test(prev))
      return true
  }
  return false
}

/** 子序列匹配：pxl → pixlr */
function subseq(q: string, s: string) {
  let i = 0
  for (const ch of s) {
    if (ch === q[i])
      i++
    if (i === q.length)
      return true
  }
  return false
}

export interface Hit { item: IndexItem, score: number, why: string }

export function searchLocal(docs: Doc[], raw: string, aliases: Record<string, string[]> = {}, limit = 8): Hit[] {
  const q = toSimplified(raw.trim().toLowerCase())
  if (!q)
    return []
  const latin = /^[a-z0-9 .\-]+$/.test(q)
  const qNoSpace = q.replace(/\s+/g, '')
  const expanded = new Set<string>([q])
  for (const [alias, targets] of Object.entries(aliases)) {
    if (q.includes(alias.toLowerCase()) || alias.toLowerCase().includes(q))
      targets.forEach(t => expanded.add(t.toLowerCase()))
  }
  const hits: Hit[] = []
  for (const d of docs) {
    let s = 0
    let why = ''
    const bump = (v: number, w: string) => {
      if (v > s) {
        s = v
        why = w
      }
    }
    for (const term of expanded) {
      const alias = term !== q
      const k = alias ? 0.9 : 1
      const short = term.length <= 2 && /^[a-z0-9]+$/.test(term)
      if (d.title === term)
        bump(120 * k, alias ? '别名' : '标题')
      else if (d.title.startsWith(term))
        bump(100 * k, alias ? '别名' : '标题')
      else if (short ? wordStart(d.title, term) : d.title.includes(term))
        bump(70 * k, alias ? '别名' : '标题')
      // 域名：只认某一段的开头（youtube.com 的 you，而不是 nytimes 中间的 yt）
      if (d.hostLabels.some(l => l.startsWith(term)) && d.hostLabels.slice(-1)[0] !== term)
        bump((d.hostLabels[0] === term || d.hostLabels[0]?.startsWith(term) ? 65 : 50) * k, '域名')
      else if (term.length >= 4 && d.host.includes(term))
        bump(35 * k, '域名')
    }
    if (latin && d.latinInitials && qNoSpace.length >= 2) {
      if (d.latinInitials === qNoSpace)
        bump(90, '首字母')
      else if (d.latinInitials.startsWith(qNoSpace))
        bump(78, '首字母')
    }
    // 英文单词缩写：bl → Bilibili，pxl → Pixlr（首字母相同 + 按顺序出现）
    if (latin && !d.latinInitials && qNoSpace.length >= 2 && qNoSpace.length <= 5) {
      const word = d.title.replace(/[^a-z0-9]/g, '')
      if (word.length > qNoSpace.length && word[0] === qNoSpace[0] && subseq(qNoSpace, word))
        bump(60, '缩写')
    }
    if (latin && d.py) {
      if (d.initials.startsWith(qNoSpace) && qNoSpace.length >= 2)
        bump(80, '首字母')
      else if (d.py.startsWith(qNoSpace))
        bump(75, '拼音')
      else if (qNoSpace.length >= 3 && d.py.includes(qNoSpace))
        bump(45, '拼音')
      else if (qNoSpace.length >= 3 && d.initials.includes(qNoSpace))
        bump(35, '首字母')
    }
    if (q.length >= 2 && (latin && q.length <= 2 ? wordStart(d.desc, q) : d.desc.includes(q)))
      bump(30, '描述')
    if (d.group.includes(q))
      bump(18, '分组')
    // 拼音搜分组 / 描述（QA：「shipin」「sp」搜不到视频类站）
    if (latin && qNoSpace.length >= 2 && d.groupPy) {
      if (d.groupPy.startsWith(qNoSpace) || (qNoSpace.length >= 4 && d.groupPy.includes(qNoSpace)))
        bump(22, '分组拼音')
      else if (d.groupInitials.startsWith(qNoSpace))
        bump(20, '分组首字母')
    }
    if (latin && qNoSpace.length >= 4 && d.descPy.includes(qNoSpace))
      bump(25, '描述拼音')
    if (!s && latin && q.length >= 3 && subseq(qNoSpace, d.title.replace(/\s+/g, '')))
      bump(20, '模糊')
    // 中文多字查询：按二元组命中率给分（“图片编辑” 命中 “在线图片编辑”）
    if (!s && HAN.test(q) && q.length >= 2) {
      const grams = Array.from({ length: q.length - 1 }, (_, i) => q.slice(i, i + 2))
      const hay = `${d.title} ${d.desc} ${d.group}`
      const n = grams.filter(g => hay.includes(g)).length
      if (n)
        bump(12 + 30 * n / grams.length, '描述')
    }
    if (s > 0) {
      // 常用的站轻微加权，不压过明显更准的匹配
      s += Math.min(15, Math.log2(1 + d.item.f) * 4)
      // 同分时首页优先于站内文章
      if (/^https?:\/\/[^/]+\/?(#.*)?$/i.test(d.item.u))
        s += 3
      hits.push({ item: d.item, score: s, why })
    }
  }
  return hits.sort((a, b) => b.score - a.score).slice(0, limit)
}

export function looksLikeUrl(s: string): string | null {
  const t = s.trim()
  if (/\s/.test(t) || t.length < 4)
    return null
  if (/^https?:\/\/[^\s/]+\.[^\s]+/i.test(t))
    return t
  if (/^[a-z0-9-]+(\.[a-z0-9-]+)+(\/\S*)?$/i.test(t) && /\.[a-z]{2,}(\/|$)/i.test(t))
    return `https://${t}`
  return null
}
