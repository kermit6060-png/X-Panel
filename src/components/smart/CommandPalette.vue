<script setup lang="ts">
// 命令面板：Ctrl/⌘+K 或 / 打开。按键即出结果，不经过大模型。
//   普通输入：本地搜（拼音/首字母/别名/域名），250ms 后语义补充
//   粘贴网址：查重 + 推荐分组，回车即加
//   > 开头：命令（整理面板、立即体检、回收站）；不带 > 时输入命令别名（回收站/trash/体检…）也会列出命令
//   Tab 或最后一行：交给 AI 助手
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useMessage, useThemeVars } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { edit, getSiteFavicon } from '@/api/panel/itemIcon'
import { useAuthStore } from '@/store'
import { invalidateIndex, loadIndex, smartInspect, smartRunHousekeeper, smartSemantic, smartSuggest, trackClick } from './api-smart'
import type { InspectResult, SiteRef, SmartIndex } from './api-smart'
import { buildDocs, looksLikeUrl, searchLocal } from './localSearch'
import type { Doc, IndexItem } from './localSearch'

const message = useMessage()
// 跟随面板自己的主题（浅色/深色/跟随系统），不只看系统 prefers-color-scheme
const themeVars = useThemeVars()
const cssVars = computed(() => ({
  '--cp-bg': themeVars.value.modalColor,
  '--cp-text': themeVars.value.textColor1,
  '--cp-sub': themeVars.value.textColor3,
  '--cp-border': themeVars.value.dividerColor,
  '--cp-hover': themeVars.value.hoverColor,
  '--cp-primary': themeVars.value.primaryColor,
}))

// ---- 文案（跟随面板语言；没接上 vue-i18n 时退回简体）----
const DICT: Record<string, Record<string, string>> = {
  'zh-CN': {
    title: '命令面板', phOwner: '搜站、粘贴网址添加、> 命令、Tab 问 AI', phGuest: '搜站，Tab 问 AI', recent: '此刻常用', quick: '快捷命令',
    inspecting: '正在看这个网址…', none: '没有匹配的站', noneHint: '按 Tab 交给 AI 联网找', select: '选择', open: '打开', askAi: '问 AI', cmd: '命令',
    tidy: '整理面板', tidyH: '死链、重复、缺描述，一张卡里勾选处理', scan: '立即体检一批', scanH: '马上检测一批链接、补几条描述',
    trash: '回收站', trashH: '30 天内删掉的站可以恢复', ai: '打开 AI 助手', aiH: '复杂的事交给它', askRow: '问 AI：', askSub: '联网查、比较、整理，交给助手',
    addTo: '添加到', dup: '已经收藏过：', dupSub: '回车打开', unreachable: '（暂时打不开）', scanning: '正在检测一批链接…', loginToAdd: '登录后可以把它加到面板', bookmark: '网页收藏',
    scanDone: '检测了 {n} 个链接', scanDead: '，{n} 个确认打不开', scanDesc: '，写了 {n} 条描述建议', retryLater: '稍后再试', aiPasted: 'AI 助手已打开，问题已复制，粘贴发送即可', aiMissing: '没找到 AI 助手',
  },
  'zh-TW': {
    title: '命令面板', phOwner: '搜站、貼網址新增、> 命令、Tab 問 AI', phGuest: '搜站，Tab 問 AI', recent: '此刻常用', quick: '快捷命令',
    inspecting: '正在看這個網址…', none: '沒有符合的站', noneHint: '按 Tab 交給 AI 上網找', select: '選擇', open: '開啟', askAi: '問 AI', cmd: '命令',
    tidy: '整理面板', tidyH: '死鏈、重複、缺描述，一張卡裡勾選處理', scan: '立即體檢一批', scanH: '馬上檢測一批連結、補幾條描述',
    trash: '回收站', trashH: '30 天內刪掉的站可以恢復', ai: '開啟 AI 助手', aiH: '複雜的事交給它', askRow: '問 AI：', askSub: '上網查、比較、整理，交給助手',
    addTo: '新增到', dup: '已經收藏過：', dupSub: 'Enter 開啟', unreachable: '（暫時打不開）', scanning: '正在檢測一批連結…', loginToAdd: '登入後可以把它加到面板', bookmark: '網頁收藏',
    scanDone: '檢測了 {n} 個連結', scanDead: '，{n} 個確認打不開', scanDesc: '，寫了 {n} 條描述建議', retryLater: '稍後再試', aiPasted: 'AI 助手已開啟，問題已複製，貼上送出即可', aiMissing: '找不到 AI 助手',
  },
  'en-US': {
    title: 'Command palette', phOwner: 'Search, paste a URL to add, > commands, Tab to ask AI', phGuest: 'Search sites, Tab to ask AI', recent: 'Frequent now', quick: 'Quick commands',
    inspecting: 'Checking this URL…', none: 'No matching sites', noneHint: 'Press Tab to let AI search the web', select: 'Select', open: 'Open', askAi: 'Ask AI', cmd: 'Commands',
    tidy: 'Tidy panel', tidyH: 'Dead links, duplicates, missing descriptions in one card', scan: 'Run a health check', scanH: 'Check a batch of links now',
    trash: 'Trash', trashH: 'Restore sites deleted in the last 30 days', ai: 'Open AI assistant', aiH: 'For anything complex', askRow: 'Ask AI: ', askSub: 'Search the web, compare, organize',
    addTo: 'Add to', dup: 'Already saved: ', dupSub: 'Enter to open', unreachable: ' (unreachable right now)', scanning: 'Checking a batch of links…', loginToAdd: 'Sign in to add it to the panel', bookmark: 'Bookmarks',
    scanDone: 'Checked {n} links', scanDead: ', {n} confirmed dead', scanDesc: ', {n} description suggestions', retryLater: 'Try again later', aiPasted: 'AI assistant opened. The question is on your clipboard, paste to send', aiMissing: 'AI assistant not found',
  },
}
let i18nLocale: { value: string } | null = null
try {
  i18nLocale = useI18n({ useScope: 'global' }).locale as any
}
catch {}
function t(k: string): string {
  const loc = String(i18nLocale?.value || document.documentElement.lang || 'zh-CN')
  const key = loc.startsWith('en') ? 'en-US' : /tw|hk|hant/i.test(loc) ? 'zh-TW' : 'zh-CN'
  return DICT[key][k] ?? DICT['zh-CN'][k] ?? k
}
const authStore = useAuthStore()
const open = ref(false)
const q = ref('')
const active = ref(0)
const inputRef = ref<HTMLInputElement | null>(null)
const index = shallowRef<SmartIndex | null>(null)
const docs = shallowRef<Doc[]>([])
const groupNames = computed(() => new Map((index.value?.groups ?? []).map(g => [g.id, g.title])))
const semHits = ref<Array<{ id: number, score: number }>>([])
const suggestList = ref<Array<SiteRef & { score: number }>>([])
const inspectRes = ref<InspectResult | null>(null)
const inspecting = ref(false)
const adding = ref(false)
const isOwner = computed(() => Boolean(authStore.token))

type Row =
  | { type: 'item', item: IndexItem, why: string, sem?: boolean }
  | { type: 'add', groupId: number, groupTitle: string, why: string }
  | { type: 'dup', ref: SiteRef }
  | { type: 'cmd', key: string, label: string, hint: string }
  | { type: 'ask', text: string }
  | { type: 'login' }

function setIndex(idx: SmartIndex | null) {
  if (!idx)
    return
  index.value = idx
  docs.value = buildDocs(idx.items, new Map(idx.groups.map(g => [g.id, g.title])))
}

// 关闭后把焦点还给打开前的元素，否则 Ctrl+K 要先点一下页面才灵
let lastFocus: HTMLElement | null = null
async function show() {
  lastFocus = document.activeElement as HTMLElement | null
  open.value = true
  q.value = ''
  active.value = 0
  inspectRes.value = null
  semHits.value = []
  nextTick(() => inputRef.value?.focus())
  setIndex(await loadIndex(setIndex))
  if (isOwner.value)
    smartSuggest().then((r: any) => { suggestList.value = r.code === 0 ? r.data : [] }).catch(() => {})
}
function hide(restoreFocus = true) {
  open.value = false
  if (restoreFocus) {
    nextTick(() => {
      const el = lastFocus && document.contains(lastFocus) ? lastFocus : document.body
      if (el === document.body && !document.body.hasAttribute('tabindex'))
        document.body.setAttribute('tabindex', '-1')
      el.focus?.({ preventScroll: true })
    })
  }
}

const COMMANDS_RAW = ['tidy', 'scan', 'trash', 'ai']
// 命令别名：中英文、繁体、拼音全拼/首字母都认（匹配时一律转小写）
const CMD_ALIASES: Record<string, string[]> = {
  tidy: ['tidy', 'organize', 'clean', 'inbox', '整理', '整理面板', '帮我整理', '待整理', '收拾', 'zhengli', 'zl', 'bwzl'],
  scan: ['scan', 'health', 'check', 'report', '体检', '體檢', '健康', '健康报告', '健康報告', '检测', '檢測', '死链', '死鏈', 'tijian', 'tj', 'jiankang', 'jkbg'],
  trash: ['trash', 'recycle', 'bin', 'restore', 'undelete', 'deleted', '回收站', '回收', '恢复', '恢復', '已删除', '已刪除', 'huishouzhan', 'hsz', 'huifu'],
  ai: ['ai', 'assistant', 'chat', 'ai助手', 'ai 助手', '助手', '问ai', '問ai', 'zhushou', 'aizs'],
}
const COMMANDS = computed(() => COMMANDS_RAW.map(key => ({ key, label: t(key), hint: t(`${key}H`) })))
const HAN_RE = /[\u4E00-\u9FFF]/
/**
 * 命令匹配（不区分大小写）。返回 2 = 与别名/名称完全一致，1 = 部分匹配，0 = 不匹配。
 * withHint：> 模式下也搜说明文字；普通输入只看名称和别名，避免误触。
 */
function cmdMatch(c: { key: string, label: string, hint: string }, raw: string, withHint: boolean): number {
  const k = raw.trim().toLowerCase()
  if (!k)
    return 1
  const kk = k.replace(/\s+/g, '')
  const names = [c.key, c.label, ...(CMD_ALIASES[c.key] ?? [])].map(x => x.toLowerCase())
  if (names.some(n => n === k || n.replace(/\s+/g, '') === kk))
    return 2
  for (const n of names) {
    const nn = n.replace(/\s+/g, '')
    const cjk = HAN_RE.test(n)
    // 别名以输入开头：tr → trash，回收 → 回收站（拉丁字母至少 2 个字符）
    if ((cjk || kk.length >= 2) && nn.startsWith(kk))
      return 1
    // 输入包含别名：「帮我整理一下」含「整理」；拉丁别名要 ≥4 个字符，免得 email 命中 ai
    if ((cjk ? nn.length >= 2 : nn.length >= 4) && kk.includes(nn))
      return 1
  }
  if (withHint && c.hint.toLowerCase().includes(k))
    return 1
  return 0
}

const url = computed(() => looksLikeUrl(q.value))
// 中文输入法下打 > 常得到全角 ＞ 或 》，一并当作命令前缀
const CMD_PREFIX = /^[>＞》]/
const isCmd = computed(() => CMD_PREFIX.test(q.value.trim()))

const rows = computed<Row[]>(() => {
  const text = q.value.trim()
  const out: Row[] = []
  if (!text) {
    for (const s of suggestList.value.slice(0, 6)) {
      const it = index.value?.items.find(i => i.id === s.id)
      if (it)
        out.push({ type: 'item', item: it, why: t('recent') })
    }
    if (isOwner.value)
      COMMANDS.value.slice(0, 2).forEach(c => out.push({ type: 'cmd', ...c }))
    return out
  }
  if (isCmd.value) {
    const k = text.slice(1).trim()
    return COMMANDS.value.filter(c => cmdMatch(c, k, true) > 0).filter(c => isOwner.value || c.key === 'ai').map(c => ({ type: 'cmd' as const, ...c }))
  }
  if (url.value && !isOwner.value)
    out.push({ type: 'login' })
  if (url.value && isOwner.value) {
    const r = inspectRes.value
    if (r?.duplicate) {
      out.push({ type: 'dup', ref: r.duplicate })
    }
    else if (r) {
      const sug = r.suggestions.length ? r.suggestions : (index.value?.groups ?? []).slice(0, 3).map(g => ({ groupId: g.id, title: g.title, why: '', score: 0 }))
      sug.forEach(s => out.push({ type: 'add', groupId: s.groupId, groupTitle: s.title, why: s.why }))
    }
  }
  // 不带 > 也能命中命令别名（回收站 / trash / 体检…）：完全一致的命令排最前，部分匹配的排在站点后面；站点照常显示
  const cmdHits = url.value
    ? []
    : COMMANDS.value
      .filter(c => isOwner.value || c.key === 'ai')
      .map(c => ({ c, m: cmdMatch(c, text, false) }))
      .filter(x => x.m > 0)
  cmdHits.filter(x => x.m === 2).forEach(x => out.push({ type: 'cmd', ...x.c }))
  // 网站导航排前面，网页收藏（阅读记录）排后面
  const local = searchLocal(docs.value, text, index.value?.aliases ?? {}, 10)
  const isBm = (it: IndexItem) => Boolean((it as any).w)
  const ordered = [...local.filter(h => !isBm(h.item)), ...local.filter(h => isBm(h.item))].slice(0, 8)
  ordered.forEach(h => out.push({ type: 'item', item: h.item, why: isBm(h.item) ? t('bookmark') : h.why }))
  const seen = new Set(ordered.map(h => h.item.id))
  for (const s of semHits.value) {
    if (seen.has(s.id) || out.length >= 12)
      continue
    const it = index.value?.items.find(i => i.id === s.id)
    if (it)
      out.push({ type: 'item', item: it, why: '意思相近', sem: true })
  }
  cmdHits.filter(x => x.m === 1).forEach(x => out.push({ type: 'cmd', ...x.c }))
  if (!url.value)
    out.push({ type: 'ask', text })
  return out
})

// v3.5 #30：同名的站各占一行：行的 key 用站 id（原来用序号，列表重排时同名站的行会被复用成一行），
// 同名时标题后面带上域名区分；无障碍文本用「 · 」把标题、说明、分组隔开（原来连成一串）
const dupTitles = computed(() => {
  const seen = new Map<string, number>()
  for (const r of rows.value) {
    if (r.type === 'item')
      seen.set(r.item.t, (seen.get(r.item.t) || 0) + 1)
  }
  return new Set([...seen].filter(([, n]) => n > 1).map(([k]) => k))
})
function rowKey(r: any, i: number) {
  return r.type === 'item' ? `item-${r.item.id}` : `${r.type}-${i}`
}
function rowLabel(r: any) {
  if (r.type === 'item')
    return [r.item.t, r.item.d || hostOf(r.item.u), groupNames.value.get(r.item.g)].filter(Boolean).join(' · ')
  if (r.type === 'cmd')
    return [r.label, r.hint].filter(Boolean).join(' · ')
  return undefined
}

// 结果是异步补进来的（语义补充、查网址、常用列表），行数变化后把高亮夹回范围内，避免高亮丢失或停在已消失的行上
watch(() => rows.value.length, (n) => {
  if (active.value >= n)
    active.value = Math.max(0, n - 1)
})
// 只有鼠标真的移动过才跟随悬停：列表在静止的鼠标下重排时（结果追加、行替换），不让高亮跳到鼠标下的行
let lastPointer = ''
function onRowMouseMove(i: number, e: MouseEvent) {
  const pos = `${e.clientX},${e.clientY}`
  if (pos === lastPointer)
    return
  lastPointer = pos
  if (active.value !== i)
    active.value = i
}

// 语义补充：本地结果少时才请求
let semTimer: ReturnType<typeof setTimeout> | undefined
let semSeq = 0
let inspSeq = 0
watch(q, (v) => {
  active.value = 0
  semHits.value = []
  clearTimeout(semTimer)
  const text = v.trim()
  if (url.value) {
    if (!isOwner.value)
      return
    inspectRes.value = null
    inspecting.value = true
    const my = ++inspSeq
    semTimer = setTimeout(async () => {
      try {
        const r: any = await smartInspect(url.value!)
        if (my === inspSeq)
          inspectRes.value = r.code === 0 ? r.data : null
      }
      finally {
        if (my === inspSeq)
          inspecting.value = false
      }
    }, 300)
    return
  }
  if (text.length < 2 || CMD_PREFIX.test(text))
    return
  if (searchLocal(docs.value, text, index.value?.aliases ?? {}, 5).length >= 5)
    return
  const my = ++semSeq
  semTimer = setTimeout(async () => {
    try {
      const r: any = await smartSemantic(text)
      if (my === semSeq && r.code === 0)
        semHits.value = r.data
    }
    catch {}
  }, 250)
})

function openItem(it: IndexItem, newTab = true) {
  trackClick(it.id)
  hide()
  if (newTab)
    window.open(it.u, '_blank', 'noopener')
  else
    window.location.href = it.u
}

async function addSite(groupId: number) {
  const r = inspectRes.value
  if (!r || adding.value)
    return
  adding.value = true
  try {
    let src = ''
    try {
      const fav: any = await getSiteFavicon(r.url)
      if (fav.code === 0 && fav.data?.iconUrl)
        src = fav.data.iconUrl
    }
    catch {}
    const res: any = await edit({ id: 0, title: r.title, url: r.url, description: r.description, itemIconGroupId: groupId, icon: { itemType: 2, src, text: '', backgroundColor: '#00000000', scale: 0 } } as any)
    if (res.code !== 0)
      throw new Error(res.msg || '添加失败')
    message.success(`已加到「${groupNames.value.get(groupId) ?? ''}」`)
    invalidateIndex()
    window.dispatchEvent(new Event('xpanel:items-changed'))
    hide()
  }
  catch (e: any) {
    message.error(e?.message || '添加失败')
  }
  finally {
    adding.value = false
  }
}

async function runCmd(key: string) {
  hide()
  if (key === 'tidy')
    window.dispatchEvent(new CustomEvent('xpanel:tidy-open', { detail: { tab: 'inbox' } }))
  else if (key === 'trash')
    window.dispatchEvent(new CustomEvent('xpanel:tidy-open', { detail: { tab: 'trash' } }))
  else if (key === 'ai')
    window.dispatchEvent(new CustomEvent('xpanel:ai-ask', { detail: { text: '' } }))
  else if (key === 'scan') {
    const loading = message.loading(t('scanning'), { duration: 0 })
    let r: any
    try {
      r = await smartRunHousekeeper()
    }
    catch (e: any) {
      r = { code: -1, msg: e?.message }
    }
    finally {
      loading.destroy()
    }
    if (r.code !== 0)
      return message.warning(r.msg || t('retryLater'))
    const fmt = (k: string, n: number) => t(k).replace('{n}', String(n))
    message.success(`${fmt('scanDone', r.data.checked)}${r.data.dead ? fmt('scanDead', r.data.dead) : ''}${r.data.described ? fmt('scanDesc', r.data.described) : ''}`)
    if (r.data.dead || r.data.described)
      window.dispatchEvent(new CustomEvent('xpanel:tidy-open', { detail: { tab: 'inbox' } }))
  }
}

/**
 * 交给 AI 助手。助手组件收到后把 detail.handled 置 true。
 * 没人接（助手组件没挂监听，或还没挂载）时：点开悬浮 AI 按钮，再补发一次；还不行就提示。
 */
function ask(text: string) {
  hide(false)
  const fire = () => {
    const detail = { text, handled: false }
    window.dispatchEvent(new CustomEvent('xpanel:ai-ask', { detail }))
    return detail.handled
  }
  if (fire())
    return
  const fab = document.querySelector<HTMLElement>('[data-xpanel-ai-fab], .ai-chat-fab')
  fab?.click()
  setTimeout(() => {
    if (fire())
      return
    if (!fab)
      return message.warning(t('aiMissing'))
    if (!text)
      return
    // 有的助手版本收到了事件却没回写 handled：再等一下看问题是不是已经出现在页面上（用户气泡或输入框），出现了就不打扰
    setTimeout(() => {
      const shown = document.body.innerText.includes(text)
        || Array.from(document.querySelectorAll<HTMLTextAreaElement | HTMLInputElement>('textarea, input')).some(el => el.value === text)
      if (shown)
        return
      navigator.clipboard?.writeText(text).catch(() => {})
      message.warning(t('aiPasted'))
    }, 900)
  }, 350)
}

function pick(row: Row, e?: KeyboardEvent | MouseEvent) {
  if (row.type === 'item')
    openItem(row.item, !(e && (e as any).shiftKey))
  else if (row.type === 'add')
    addSite(row.groupId)
  else if (row.type === 'dup')
    window.open(row.ref.url, '_blank', 'noopener')
  else if (row.type === 'cmd')
    runCmd(row.key)
  else if (row.type === 'ask')
    ask(row.text)
  else if (row.type === 'login')
    window.location.hash = '#/login'
}

function onKey(e: KeyboardEvent) {
  const n = rows.value.length
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    active.value = n ? (active.value + 1) % n : 0
    scrollActive()
  }
  else if (e.key === 'ArrowUp') {
    e.preventDefault()
    active.value = n ? (active.value - 1 + n) % n : 0
    scrollActive()
  }
  else if (e.key === 'Enter') {
    e.preventDefault()
    const r = rows.value[active.value]
    if (r)
      pick(r, e)
  }
  else if (e.key === 'Tab' && !e.isComposing) {
    e.preventDefault()
    e.stopPropagation()
    ask(q.value.trim())
  }
  else if (e.key === 'Escape') {
    hide()
  }
}
const listRef = ref<HTMLElement | null>(null)
function scrollActive() {
  nextTick(() => listRef.value?.querySelector('.cp-row.on')?.scrollIntoView({ block: 'nearest' }))
}

// 双击修饰键呼出（默认双击 Ctrl，Mac 上 ⌘ 也算）。
// 不用 Shift：中文输入法用 Shift 切中英文，双击会来回切；不用 Alt：Windows 上单按 Alt 会激活浏览器菜单栏。
// 想换键：localStorage['xpanel-palette-double'] = 'Control' | 'Shift' | 'Alt' | 'off'
const DOUBLE_TAP_MS = 350
let tapKey = ''
let tapAt = 0
let tapClean = false // 按下到松开之间没有按别的键，才算一次“单独敲”
function doubleKey(): string[] {
  const v = (localStorage.getItem('xpanel-palette-double') || 'Control').trim()
  if (v === 'off')
    return []
  return v === 'Control' ? ['Control', 'Meta'] : [v]
}
function onTapDown(e: KeyboardEvent) {
  if (!doubleKey().includes(e.key)) {
    tapKey = ''
    tapClean = false
    return
  }
  if (!e.repeat)
    tapClean = true
}
function onTapUp(e: KeyboardEvent) {
  if (!tapClean || !doubleKey().includes(e.key)) {
    tapClean = false
    return
  }
  tapClean = false
  const now = Date.now()
  const k = e.key === 'Meta' ? 'Control' : e.key
  if (tapKey === k && now - tapAt <= DOUBLE_TAP_MS) {
    tapKey = ''
    if ((e as any).isComposing)
      return
    open.value ? hide() : show()
    return
  }
  tapKey = k
  tapAt = now
}
const onBlurWin = () => {
  tapKey = ''
  tapClean = false
}

function globalKey(e: KeyboardEvent) {
  onTapDown(e)
  const tgt = e.target as HTMLElement | null
  const typing = tgt && (tgt.tagName === 'INPUT' || tgt.tagName === 'TEXTAREA' || tgt.isContentEditable)
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    open.value ? hide() : show()
  }
  else if (e.key === '/' && !typing && !open.value) {
    e.preventDefault()
    show()
  }
}
const onOpenEvt = () => show()
onMounted(() => {
  window.addEventListener('keydown', globalKey)
  window.addEventListener('keyup', onTapUp)
  window.addEventListener('blur', onBlurWin)
  window.addEventListener('xpanel:palette-open', onOpenEvt)
  window.addEventListener('xpanel:items-changed', invalidateIndex)
  // 预热索引，第一次按 Ctrl+K 也是秒开
  loadIndex(setIndex).then(setIndex)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', globalKey)
  window.removeEventListener('keyup', onTapUp)
  window.removeEventListener('blur', onBlurWin)
  window.removeEventListener('xpanel:palette-open', onOpenEvt)
  window.removeEventListener('xpanel:items-changed', invalidateIndex)
  clearTimeout(semTimer)
})

function hostOf(u: string) {
  try {
    return new URL(u).hostname.replace(/^www\./, '')
  }
  catch {
    return u
  }
}
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="cp-mask" @mousedown.self="hide()">
      <div class="cp-box" role="dialog" :aria-label="t('title')" :style="cssVars">
        <div class="cp-input-row">
          <svg class="cp-icon" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></svg>
          <input
            ref="inputRef" v-model="q" class="cp-input" spellcheck="false" autocomplete="off"
            :placeholder="isOwner ? t('phOwner') : t('phGuest')"
            @keydown="onKey"
          >
          <kbd class="cp-kbd">Esc</kbd>
        </div>
        <div ref="listRef" class="cp-list">
          <div v-if="!q.trim() && rows.length" class="cp-section">
            {{ suggestList.length ? t('recent') : t('quick') }}
          </div>
          <div v-if="url && inspecting" class="cp-hint">
            {{ t('inspecting') }}
          </div>
          <div
            v-for="(r, i) in rows" :key="rowKey(r, i)" class="cp-row" :class="{ on: i === active }"
            :aria-label="rowLabel(r)"
            @mousemove="onRowMouseMove(i, $event)" @click="pick(r, $event)"
          >
            <template v-if="r.type === 'item'">
              <img v-if="r.item.i" class="cp-fav" :src="r.item.i" alt="" loading="lazy">
              <span v-else class="cp-fav cp-fav-text">{{ r.item.t.slice(0, 1) }}</span>
              <span class="cp-main">
                <span class="cp-title">{{ r.item.t }}<span v-if="dupTitles.has(r.item.t)" class="cp-host"> · {{ hostOf(r.item.u) }}</span></span>
                <span class="cp-sub"><span class="cp-sep" aria-hidden="true">— </span>{{ r.item.d || hostOf(r.item.u) }}</span>
              </span>
              <span class="cp-tag" :class="{ sem: r.sem }">{{ groupNames.get(r.item.g) }}<template v-if="r.why && r.why !== '标题'"> · {{ r.why }}</template></span>
            </template>
            <template v-else-if="r.type === 'add'">
              <span class="cp-fav cp-fav-plus">+</span>
              <span class="cp-main">
                <span class="cp-title">{{ t('addTo') }}「{{ r.groupTitle }}」</span>
                <span class="cp-sub">{{ inspectRes?.title }}<template v-if="inspectRes && !inspectRes.reachable">{{ t('unreachable') }}</template></span>
              </span>
              <span class="cp-tag">{{ r.why }}</span>
            </template>
            <template v-else-if="r.type === 'dup'">
              <span class="cp-fav cp-fav-warn">!</span>
              <span class="cp-main">
                <span class="cp-title">{{ t('dup') }}{{ r.ref.title }}</span>
                <span class="cp-sub">「{{ r.ref.groupName }}」 · {{ t('dupSub') }}</span>
              </span>
            </template>
            <template v-else-if="r.type === 'cmd'">
              <span class="cp-fav cp-fav-cmd">›</span>
              <span class="cp-main">
                <span class="cp-title">{{ r.label }}</span>
                <span class="cp-sub">{{ r.hint }}</span>
              </span>
            </template>
            <template v-else-if="r.type === 'login'">
              <span class="cp-fav cp-fav-cmd">→</span>
              <span class="cp-main">
                <span class="cp-title">{{ t('loginToAdd') }}</span>
              </span>
            </template>
            <template v-else>
              <span class="cp-fav cp-fav-ai">AI</span>
              <span class="cp-main">
                <span class="cp-title">{{ t('askRow') }}{{ r.text }}</span>
                <span class="cp-sub">{{ t('askSub') }}</span>
              </span>
              <kbd class="cp-kbd">Tab</kbd>
            </template>
          </div>
          <div v-if="q.trim() && !isCmd && !url && !rows.some(r => r.type === 'item') && !inspecting" class="cp-empty">
            {{ t('none') }}<span class="cp-empty-sub"> · {{ t('noneHint') }}</span>
          </div>
        </div>
        <div class="cp-foot">
          <span><kbd>↑</kbd><kbd>↓</kbd> {{ t('select') }}</span>
          <span><kbd>↵</kbd> {{ t('open') }}</span>
          <span><kbd>Tab</kbd> {{ t('askAi') }}</span>
          <span><kbd>&gt;</kbd> {{ t('cmd') }}</span>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.cp-mask { position: fixed; inset: 0; z-index: 3000; background: rgba(10, 12, 24, .38); backdrop-filter: blur(3px); display: flex; justify-content: center; align-items: flex-start; padding-top: 14vh; }
.cp-box { width: min(640px, calc(100vw - 24px)); border-radius: 16px; background: var(--cp-bg, rgba(255, 255, 255, .96)); color: var(--cp-text, #1d2130); box-shadow: 0 24px 60px rgba(0, 0, 0, .28); overflow: hidden; display: flex; flex-direction: column; max-height: 70vh; }
.cp-input-row { display: flex; align-items: center; gap: 10px; padding: 14px 16px; border-bottom: 1px solid var(--cp-border, rgba(0, 0, 0, .06)); }
.cp-icon { opacity: .5; flex: none; }
.cp-input { flex: 1; border: none; outline: none; background: transparent; font-size: 17px; color: inherit; }
.cp-list { overflow-y: auto; padding: 6px; }
.cp-section, .cp-hint { font-size: 12px; opacity: .55; padding: 6px 10px; }
.cp-row { display: flex; align-items: center; gap: 12px; padding: 9px 10px; border-radius: 10px; cursor: pointer; }
.cp-row.on { background: var(--cp-hover, rgba(124, 92, 255, .12)); box-shadow: inset 2px 0 0 var(--cp-primary, #6a4cff); }
.cp-fav { width: 26px; height: 26px; border-radius: 7px; flex: none; object-fit: contain; }
.cp-fav-text, .cp-fav-plus, .cp-fav-warn, .cp-fav-cmd, .cp-fav-ai { display: inline-flex; align-items: center; justify-content: center; font-size: 13px; font-weight: 600; background: rgba(124, 92, 255, .14); color: #6a4cff; }
.cp-fav-plus { background: rgba(0, 160, 120, .14); color: #00876f; font-size: 17px; }
.cp-fav-warn { background: rgba(230, 120, 0, .15); color: #c66a00; }
.cp-fav-ai { font-size: 11px; }
.cp-main { flex: 1; min-width: 0; display: flex; flex-direction: column; }
.cp-title { font-size: 14.5px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.cp-sep { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; }
.cp-host { opacity: .6; font-weight: normal; font-size: 12px; }
.cp-sub { font-size: 12px; opacity: .55; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.cp-tag { font-size: 12px; opacity: .55; white-space: nowrap; flex: none; }
.cp-tag.sem { color: #6a4cff; opacity: .8; }
.cp-kbd, .cp-foot kbd { font: 11px ui-monospace, monospace; padding: 2px 6px; border-radius: 5px; border: 1px solid var(--cp-border, rgba(0, 0, 0, .12)); opacity: .7; }
.cp-foot { display: flex; gap: 16px; padding: 8px 16px; font-size: 12px; opacity: .6; border-top: 1px solid var(--cp-border, rgba(0, 0, 0, .06)); }
.cp-foot kbd { margin-right: 3px; }
.cp-foot span { white-space: nowrap; }
.cp-empty { padding: 18px 12px; text-align: center; font-size: 13.5px; color: var(--cp-sub, #888); }
.cp-empty-sub { opacity: .8; }
@media (max-width: 640px) { .cp-foot { display: none; } .cp-mask { padding-top: 8vh; } }
/* 深色由 naive-ui 主题变量驱动（跟随面板设置），不再单看系统 */
</style>
