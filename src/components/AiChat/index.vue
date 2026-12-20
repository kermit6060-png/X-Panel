<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { NButton, NCheckbox, NInput, useMessage } from 'naive-ui'
import { AiStreamError, aiChatBrief, aiChatSession, aiChatSessions, aiChatStream, aiClaimProposal, aiDeleteSession, aiReportProposal, aiUndoProposal, isReadOnlyIntent } from '@/api/panel/aiChat'
import type { AiChange, AiChatBrief, AiExecItem, AiProposal, AiSessionBrief, AiSite } from '@/api/panel/aiChat'
import { batchGenerateDescriptions } from '@/api/panel/itemIcon'
// sun-panel 的分组接口；如果你的项目里名字不同，改这一行即可（只有“新建分组”用到）
import { useAuthStore } from '@/store'
import { AUTH_ACTIVE_SESSION_CHANGED_EVENT } from '@/store/modules/auth/helper'
import { clearAiChatLocalCache } from '@/utils/authCache'
import { dedupeSitesByUrl, renderMarkdown, stripDanglingLinks } from './safeMarkdown'

const authStore = useAuthStore()
const message = useMessage()
const open = ref(false)
function onAiAsk(e: any) {
  if (e.detail)
    e.detail.handled = true
  open.value = true
  loadBrief()
  const text = e.detail?.text
  if (text) {
    input.value = text
    send()
  }
}
onMounted(() => {
  window.addEventListener('xpanel:ai-ask', onAiAsk)
  window.addEventListener(AUTH_ACTIVE_SESSION_CHANGED_EVENT, resetForAuthChange)
  // v3.4：本地缓存丢了（清缓存、别的标签页覆盖、换浏览器窗口）但会话还在：从服务端把对话和确认卡原样恢复
  if (sessionId && authStore.token && !msgs.value.some(m => m.role === 'user'))
    loadSession(sessionId, true)
  else
    syncProposalStatus()
})
const fabPos = ref<{ x: number, y: number } | null>(null)
try {
  const saved = localStorage.getItem('xpanel-ai-fab-pos')
  if (saved)
    fabPos.value = JSON.parse(saved)
}
catch {}
let dragMoved = false
const panelPos = ref<{ x: number, y: number } | null>(null)
function panelPointerDown(e: PointerEvent) {
  if ((e.target as HTMLElement).closest('button'))
    return
  const panel = (e.currentTarget as HTMLElement).closest('.ai-chat-panel') as HTMLElement
  const rect = panel.getBoundingClientRect()
  const startX = e.clientX
  const startY = e.clientY
  const move = (ev: PointerEvent) => {
    panelPos.value = {
      x: Math.min(Math.max(4, rect.left + ev.clientX - startX), window.innerWidth - 80),
      y: Math.min(Math.max(4, rect.top + ev.clientY - startY), window.innerHeight - 80),
    }
  }
  const up = () => {
    window.removeEventListener('pointermove', move)
    window.removeEventListener('pointerup', up)
  }
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', up)
}
function fabPointerDown(e: PointerEvent) {
  dragMoved = false
  const startX = e.clientX
  const startY = e.clientY
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const move = (ev: PointerEvent) => {
    const dx = ev.clientX - startX
    const dy = ev.clientY - startY
    if (Math.abs(dx) + Math.abs(dy) > 6)
      dragMoved = true
    if (dragMoved) {
      fabPos.value = {
        x: Math.min(Math.max(8, rect.left + dx), window.innerWidth - 60),
        y: Math.min(Math.max(8, rect.top + dy), window.innerHeight - 60),
      }
    }
  }
  const up = () => {
    window.removeEventListener('pointermove', move)
    window.removeEventListener('pointerup', up)
    if (dragMoved && fabPos.value) {
      try {
        localStorage.setItem('xpanel-ai-fab-pos', JSON.stringify(fabPos.value))
      }
      catch {}
    }
  }
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', up)
}
function fabClick() {
  if (dragMoved)
    return
  open.value = true
  loadBrief()
  syncProposalStatus()
  scrollBottom()
}

// ---------------- 对话状态 ----------------
interface ExecResult { index: number, ok: boolean, error?: string, undone?: boolean, undoError?: string }
interface Msg {
  /** 稳定 id：渲染 key 和流式写回都按它找消息，数组被整体替换后也不会写错位置（QA r4 D2） */
  id?: string
  /** 开场白（简报）：只更新这一条，不和对话混在一起 */
  greeting?: boolean
  role: 'user' | 'assistant'
  content: string
  sites?: AiSite[]
  proposal?: AiProposal | null
  selected?: number[]
  pstate?: 'pending' | 'running' | 'done' | 'cancelled'
  results?: ExecResult[]
  canUndo?: boolean
  streaming?: boolean
  status?: string
  /** 卡片上的提示（claim 失败原因、服务端状态说明），刷新后保留 */
  notice?: string
  /** /result 回报失败时暂存，下次打开/挂载时补报 */
  unreported?: { results: ExecResult[] }
  /** v3.5 #5：执行中点了「停止」，剩下没执行的条目不再执行 */
  cancelApply?: boolean
}

let msgSeq = 0
function newId() {
  msgSeq++
  return `m${Date.now().toString(36)}${msgSeq}`
}
const input = ref('')
// 快捷按钮一行横滑 + 左右箭头；输入框鼠标跟随高光
const chipsEl = ref<HTMLElement | null>(null)
const chipsLeft = ref(false)
const chipsRight = ref(false)
function updateChipArrows() {
  const el = chipsEl.value
  if (!el)
    return
  chipsLeft.value = el.scrollLeft > 2
  chipsRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 2
}
function scrollChips(dir: number) {
  const el = chipsEl.value
  if (el)
    el.scrollBy({ left: dir * Math.max(120, el.clientWidth * 0.6), behavior: 'smooth' })
}
function onChipsWheel(e: WheelEvent) {
  const el = chipsEl.value
  if (el && Math.abs(e.deltaY) > Math.abs(e.deltaX) && el.scrollWidth > el.clientWidth) {
    el.scrollLeft += e.deltaY
    e.preventDefault()
  }
}
function onGlowMove(e: MouseEvent) {
  const el = e.currentTarget as HTMLElement
  const r = el.getBoundingClientRect()
  el.style.setProperty('--mx', `${e.clientX - r.left}px`)
  el.style.setProperty('--my', `${e.clientY - r.top}px`)
  el.style.setProperty('--glow', '1')
}
function onGlowLeave(e: MouseEvent) {
  (e.currentTarget as HTMLElement).style.setProperty('--glow', '0')
}
// 面板打开/尺寸变化时重算箭头（面板初始可能隐藏，宽度为 0）
let chipsRO: ResizeObserver | undefined
watch(chipsEl, (el) => {
  chipsRO?.disconnect()
  if (el && typeof ResizeObserver !== 'undefined') {
    chipsRO = new ResizeObserver(updateChipArrows)
    chipsRO.observe(el)
  }
  updateChipArrows()
})
onBeforeUnmount(() => chipsRO?.disconnect())

const sending = ref(false)
const elapsed = ref(0)
let elapsedTimer: ReturnType<typeof setInterval> | undefined
let abortCtrl: AbortController | null = null
const listRef = ref<HTMLElement | null>(null)
const SESSION_KEY = 'xpanel-ai-session'
const MSGS_KEY = 'xpanel-ai-chat-v2'
const OWNER_KEY = 'xpanel-ai-owner'
// 对话缓存的归属：访客 / 某个登录会话（token 的短哈希，不落明文）。
// 归属对不上（登录、退出、切号、token 失效后重登）一律丢弃，避免 A 的对话出现在 B 或访客面前。
function ownerOf(token: string | null): string {
  const tk = (token || '').trim()
  if (!tk)
    return 'guest'
  let h = 0x811C9DC5
  for (let i = 0; i < tk.length; i++) {
    h ^= tk.charCodeAt(i)
    h = Math.imul(h, 0x01000193) >>> 0
  }
  return `u${h.toString(36)}`
}
try {
  if (localStorage.getItem(OWNER_KEY) !== ownerOf(authStore.token)) {
    clearAiChatLocalCache()
    localStorage.setItem(OWNER_KEY, ownerOf(authStore.token))
  }
}
catch {}
// 每次登录态变化 +1；进行中的请求/执行回来时发现代数变了就丢弃结果，不写回新用户的对话
let authEpoch = 0
let sessionId: string | null = localStorage.getItem(SESSION_KEY)

const GUEST_BANNER = '访客模式：找站、聊天、联网查资料都可以（只看公开分组）。添加、整理要登录后才行。'
/** 默认开场白：按当前登录态立即给出（访客第一次打开就有访客提示，不等简报接口，QA r4 D4） */
function defaultGreeting(): Msg {
  return { id: newId(), greeting: true, role: 'assistant', content: authStore.token ? '你好，我是面板 AI。找站、贴网址添加、整理收藏都可以跟我说，改动前会先让你确认。' : GUEST_BANNER }
}
function loadMsgs(): Msg[] {
  try {
    const arr = JSON.parse(localStorage.getItem(MSGS_KEY) || '[]')
    if (Array.isArray(arr) && arr.length) {
      const out: Msg[] = arr.slice(-30)
      for (const m of out) {
        if (!m.id)
          m.id = newId()
        // 刷新前没写完的流：不再显示“思考中”
        m.streaming = false
        m.status = undefined
      }
      return out
    }
  }
  catch {}
  return [defaultGreeting()]
}
const msgs = ref<Msg[]>(loadMsgs())
function saveMsgs() {
  try {
    // 撤销函数存不了，刷新后撤销按钮自然消失
    localStorage.setItem(OWNER_KEY, ownerOf(authStore.token))
    localStorage.setItem(MSGS_KEY, JSON.stringify(msgs.value.slice(-30).map(m => ({ ...m, canUndo: false, streaming: false, status: undefined, pstate: m.pstate === 'running' ? 'pending' : m.pstate }))))
    if (sessionId)
      localStorage.setItem(SESSION_KEY, sessionId)
  }
  catch {}
}
function scrollBottom() {
  nextTick(() => {
    if (listRef.value)
      listRef.value.scrollTop = listRef.value.scrollHeight
  })
}

// ---------------- 开场白 ----------------
const TIPS = [
  '试试问我「有没有处理图片的站」，收藏里没有合适的我会联网找权威的。',
  '贴个网址说「加到常用」，我查重、抓标题、写描述，你确认就入库。',
  '说「帮我整理一下」，我体检收藏，把要改的列成一张可勾选的确认卡。',
  '说「检测一下死链」，我分批探活，打不开的列出来你选着删。',
  '说「把 xx 改名成 yy」或「新建一个设计分组」，我都能办。',
  '说「以后新站默认放到常用」，我会记住这个习惯。',
]
function greeting(b: AiChatBrief | null): string {
  if (!authStore.token || b?.guest || b?.anonymous)
    return GUEST_BANNER
  const tip = TIPS[Math.floor(Math.random() * TIPS.length)]
  if (!b)
    return tip
  const issues = [b.duplicates ? `${b.duplicates} 组重复站` : '', b.noDescription ? `${b.noDescription} 个站没描述` : '', b.noIcon ? `${b.noIcon} 个站没图标` : ''].filter(Boolean)
  return issues.length
    ? `你的面板有 ${b.total} 个站、${b.groups} 个分组。顺便发现 ${issues.join('、')}，说「帮我整理」我出一张确认卡。`
    : `你的面板有 ${b.total} 个站、${b.groups} 个分组，状态健康。${tip}`
}
let briefLoaded = false
async function loadBrief(force = false) {
  if (briefLoaded && !force)
    return
  briefLoaded = true
  const ep = authEpoch
  try {
    const res: any = await aiChatBrief()
    if (ep !== authEpoch)
      return
    const b = res.code === 0 ? res.data as AiChatBrief : null
    // 只就地更新开场白那一条；对话已经开始（有用户消息）就不动，避免把回答挤到开场白的位置（QA r4 D2）
    const g = msgs.value.find(m => m.greeting)
    if (g && !msgs.value.some(m => m.role === 'user'))
      g.content = greeting(b)
    else if (!msgs.value.length)
      msgs.value = [{ ...defaultGreeting(), content: greeting(b) }]
  }
  catch {}
}
/** 登录 / 退出 / 切号 / token 失效：清空全部 AI 对话状态（内存 + 本地缓存），不让上一个身份的内容留在抽屉里 */
function resetForAuthChange() {
  authEpoch++
  abortCtrl?.abort()
  abortCtrl = null
  clearTimeout(undoTimer)
  clearInterval(elapsedTimer)
  sending.value = false
  input.value = ''
  sessionId = null
  briefLoaded = false
  clearAiChatLocalCache()
  try {
    localStorage.setItem(OWNER_KEY, ownerOf(authStore.token))
  }
  catch {}
  msgs.value = loadMsgs()
  if (open.value)
    loadBrief(true)
}
watch(() => authStore.token, (next, prev) => {
  if ((next || '') !== (prev || ''))
    resetForAuthChange()
})

// v3.5 #29：「新对话」和「打开历史/恢复会话」都会整体替换消息列表；慢的那个请求回来时如果视图已经换过了就丢弃，
// 不再把旧对话（或旧开场白）盖回新对话上
let viewSeq = 0
function resetChat() {
  viewSeq++
  queued.value = ''
  // 2026-12-21 实测：新对话没清输入框草稿，会把上一步没发出的话带进新对话
  input.value = ''
  abortCtrl?.abort()
  // v3.4：旧对话保存在服务端，「历史」里随时能打开（QA：新对话把旧会话直接丢了）
  sessionId = null
  localStorage.removeItem(SESSION_KEY)
  msgs.value = [defaultGreeting()]
  showHistory.value = false
  const seq = viewSeq
  loadBrief(true).then(() => {
    if (seq === viewSeq)
      saveMsgs()
  })
}

// ---------------- 对话历史（v3.4） ----------------
const showHistory = ref(false)
const historyLoading = ref(false)
const sessions = ref<AiSessionBrief[]>([])
const currentSid = ref<string | null>(null)
async function toggleHistory() {
  showHistory.value = !showHistory.value
  currentSid.value = sessionId
  if (!showHistory.value)
    return
  historyLoading.value = true
  const ep = authEpoch
  try {
    const r: any = await aiChatSessions()
    if (ep === authEpoch)
      sessions.value = r?.code === 0 ? (r.data?.sessions ?? []) : []
  }
  catch {
    sessions.value = []
  }
  finally {
    historyLoading.value = false
  }
}
function timeOf(ms: number) {
  const d = new Date(ms)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getMonth() + 1}/${d.getDate()} ${p(d.getHours())}:${p(d.getMinutes())}`
}
/** 服务端会话 → 本地消息（含确认卡、每条结果、最终状态；已处理的卡不会复活成「确认」） */
function msgsFromServer(list: Array<{ role: 'user' | 'assistant', content: string, meta?: any }>): Msg[] {
  const out: Msg[] = []
  for (const r of list) {
    const m: Msg = { id: newId(), role: r.role, content: r.content }
    const meta = r.meta || {}
    if (r.role === 'assistant' && meta.proposal && Array.isArray(meta.proposal.changes)) {
      const st = String(meta.proposalStatus || meta.proposal.status || 'pending')
      m.proposal = { ...meta.proposal, status: st }
      m.selected = meta.proposal.changes.map((c: AiChange) => c.index)
      m.pstate = st === 'pending' ? 'pending' : st === 'cancelled' ? 'cancelled' : 'done'
      if (Array.isArray(meta.proposalResults))
        m.results = meta.proposalResults.map((x: any) => ({ index: x.index, ok: x.ok, error: x.error, undone: x.undone, undoError: x.undoError }))
      if (st === 'executing')
        m.notice = meta.proposalRetry ? '这张卡执行到一半没有完成，可以再点一次确认（已生效的条目不会重复执行）' : STATUS_NOTICE.executing
      if (st === 'executing' && meta.proposalRetry)
        m.pstate = 'pending'
    }
    out.push(m)
  }
  return out
}
async function loadSession(id: string, silent = false) {
  const ep = authEpoch
  const seq = ++viewSeq
  try {
    const r: any = await aiChatSession(id)
    if (ep !== authEpoch || seq !== viewSeq)
      return
    if (r?.code !== 0) {
      if (!silent)
        message.warning(r?.msg || '这段对话打不开了')
      return
    }
    const list = msgsFromServer(r.data?.messages ?? [])
    abortCtrl?.abort()
    sessionId = id
    msgs.value = list.length ? list : [defaultGreeting()]
    showHistory.value = false
    saveMsgs()
    scrollBottom()
  }
  catch {
    if (!silent)
      message.error('读取历史失败')
  }
}
async function deleteSession(id: string) {
  const r: any = await aiDeleteSession(id).catch(() => null)
  if (r?.code !== 0) {
    message.warning(r?.msg || '删除失败')
    return
  }
  sessions.value = sessions.value.filter(x => x.id !== id)
  if (sessionId === id)
    resetChat()
}

// ---------------- 发送 ----------------
const copiedId = ref('')
function copyMsg(text: string, id = '') { navigator.clipboard?.writeText(text); copiedId.value = id; message.success('已复制'); setTimeout(() => { if (copiedId.value === id) copiedId.value = '' }, 2000) }
function retryLast() {
  const lastUser = [...msgs.value].reverse().find(m => m.role === 'user')
  if (!lastUser || sending.value) return
  msgs.value = msgs.value.slice(0, msgs.value.lastIndexOf(lastUser))
  input.value = lastUser.content
  send()
}
function openTrash() {
  window.dispatchEvent(new CustomEvent('xpanel:tidy-open', { detail: { tab: 'trash' } }))
}

// v3.5 #32：回答还在输出时也能发：先排队，当前回答结束后自动发送（原来发送按钮被换成停止，打的字静默留在输入框里）
const queued = ref('')
async function send() {
  const text = input.value.trim()
  if (!text)
    return
  if (sending.value) {
    queued.value = text
    input.value = ''
    message.info('已排队：当前回答结束后自动发送')
    return
  }
  input.value = ''
  if (/回收站/.test(text) && /(打开|看看|查看|显示)/.test(text)) { window.dispatchEvent(new CustomEvent('xpanel:tidy-open', { detail: { tab: 'trash' } })); msgs.value.push({ id: newId(), role: 'user', content: text }, { id: newId(), role: 'assistant', content: '回收站已打开。' }); return }
  msgs.value.push({ id: newId(), role: 'user', content: text })
  const replyId = newId()
  msgs.value.push({ id: replyId, role: 'assistant', content: '', streaming: true, status: '思考中' })
  const pushed = msgs.value[msgs.value.length - 1]
  // 流式写回按 id 找消息：数组被整体替换（恢复缓存、简报回来）后也写到同一条，不会出现在别处或重复（QA r4 D2）
  const target = (): Msg => msgs.value.find(m => m.id === replyId) || pushed
  const msg = new Proxy({} as Msg, {
    get: (_t, k) => (target() as any)[k],
    set: (_t, k, v) => { (target() as any)[k] = v; return true },
  })
  sending.value = true
  elapsed.value = 0
  elapsedTimer = setInterval(() => elapsed.value++, 1000)
  abortCtrl = new AbortController()
  const ep = authEpoch
  const live = () => ep === authEpoch
  scrollBottom()
  const handlers = {
    onSession: (id: string) => { if (live()) sessionId = id },
    // 心跳（heartbeat）只用来保活：已经在出字或已有状态时不改动，绝不当正文
    onProgress: (t: string, hb?: boolean) => { if (hb && (msg.content || msg.status)) return; msg.status = t },
    onDelta: (t: string) => { msg.content += t; msg.status = ''; scrollBottom() },
    onSites: (s: AiSite[]) => { msg.sites = dedupeSitesByUrl(s) },
    onProposal: (p: AiProposal) => { setProposal(msg, p) },
    // r7：纠正只给站名时服务端作废旧卡，旧卡同步变成「已取消」
    onProposalCancelled: (id: string) => {
      const old = msgs.value.find(x => x.proposal?.id === id)
      if (old && old.pstate !== 'running') {
        applyServerStatus(old, 'cancelled')
        saveMsgs()
        bcPost({ type: 'proposal', id, status: 'cancelled' })
      }
    },
  }
  try {
    let res
    try {
      res = await aiChatStream(text, sessionId, handlers, abortCtrl.signal)
    }
    catch (e: any) {
      // v3.5 #3：只读的问题、还没收到任何正文时连接失败（Failed to fetch / network error）→ 自动重试一次；写操作绝不自动重发
      if (e instanceof AiStreamError && e.kind !== 'http' && !e.gotText && !msg.content && isReadOnlyIntent(text) && live() && !abortCtrl.signal.aborted) {
        msg.status = '连接中断，自动重试一次'
        res = await aiChatStream(text, sessionId, handlers, abortCtrl.signal)
      }
      else {
        throw e
      }
    }
    if (!live())
      return
    sessionId = res.sessionId || sessionId
    msg.content = res.reply
    msg.sites = res.sites ? dedupeSitesByUrl(res.sites) : res.sites
    if (res.proposal && !msg.proposal)
      setProposal(msg, res.proposal)
  }
  catch (e: any) {
    // v3.5 #7：中途断开时，半截的「[站名](网址」不留成假链接
    const partial = stripDanglingLinks(msg.content || '')
    if (e?.name === 'AbortError') {
      msg.content = partial ? `${partial}\n\n（已停止）` : '（已停止）'
    }
    else {
      const why = e instanceof AiStreamError && e.kind === 'idle'
        ? `连接中断：${e.message}`
        : `连接中断：${e?.message || e}`
      msg.content = partial
        ? `${partial}\n\n（${why}。可以点「重试」，或说「继续」）`
        : `请求失败（${why}）。可以点下面的「重试」；「健康报告」「检测死链」「查重」这类说法不需要模型，通常几秒就有结果。`
    }
  }
  finally {
    msg.streaming = false
    msg.status = ''
    if (live()) {
      sending.value = false
      clearInterval(elapsedTimer)
      saveMsgs()
      scrollBottom()
      // 排队的消息：当前回答结束后自动发出
      if (queued.value) {
        const next = queued.value
        queued.value = ''
        input.value = next
        nextTick(() => send())
      }
    }
  }
}
function setProposal(m: Msg, p: AiProposal) {
  m.proposal = p
  m.selected = p.changes.map(c => c.index)
  m.pstate = 'pending'
}

// ---------------- 确认卡执行 ----------------
type Undo = () => Promise<void>
const undoMap = new WeakMap<object, Array<{ index: number, undo: Undo }>>()
let undoTimer: ReturnType<typeof setTimeout> | undefined

/** 文字图标（与服务端 LetterAvatar 一致）：中文取首字，英文取前两个字母 */
function letterIcon(title: string, url: string) {
  const pick = (s: string) => {
    const t = (s || '').trim()
    const han = /^[^A-Za-z0-9\u4E00-\u9FFF]*([\u4E00-\u9FFF])/.exec(t)
    const lat = /^[^A-Za-z0-9\u4E00-\u9FFF]*([A-Za-z0-9]{1,2})/.exec(t)
    if (han && (!lat || t.indexOf(han[1]) < t.indexOf(lat[1])))
      return han[1]
    if (lat)
      return lat[1][0].toUpperCase() + lat[1].slice(1).toLowerCase()
    return ''
  }
  let host = ''
  try {
    host = new URL(url).hostname.replace(/^www\./, '')
  }
  catch {}
  return { itemType: 1, src: '', text: pick(title) || pick(host) || '站', backgroundColor: '#00000000', scale: 0 }
}

function iconOf(json?: string) {
  try {
    const ic = JSON.parse(json || '{}')
    if (ic && typeof ic === 'object')
      return { itemType: 2, src: '', text: '', backgroundColor: '#00000000', scale: 0, ...ic }
  }
  catch {}
  return { itemType: 2, src: '', text: '', backgroundColor: '#00000000', scale: 0 }
}
function must(res: any, what: string) {
  if (res?.code !== 0)
    throw new Error(res?.msg || `${what}失败`)
  return res
}

/** 执行成功的条目，交给首页就地更新（不必等整表重新拉取） */
interface LiveOp { op: string, itemId?: number, groupId?: number, fromGroupId?: number, item?: Record<string, any> }

/**
 * 前端只执行「批量补描述」（要逐轮调模型、显示进度；服务端 /result 再按数据库核对）。
 * 其它操作一律由服务端执行并回读核对（claim execute）。2026-12-20 假成功根治：
 * 原来 switch 没有 fill_icon 分支也没有 default，落空返回 undefined，调用方照样记 ✓——任何漏掉的操作都会重演。
 * 现在：不认识的、本该服务端执行却没执行的，一律抛错记 ✗。
 */
async function execChange(c: AiChange, m: Msg, ops: LiveOp[]): Promise<Undo | undefined> {
  switch (c.op) {
    case 'batch_fill': {
      let done = 0
      let failed = 0
      let remaining = -1
      for (let round = 0; round < 20 && remaining !== 0; round++) {
        if (m.cancelApply) {
          m.status = ''
          throw new Error(`已停止：补了 ${done} 个，还剩 ${remaining < 0 ? '若干' : remaining} 个没补`)
        }
        const d = must(await batchGenerateDescriptions(), '批量补描述').data || {}
        done += d.success ?? 0
        failed += d.failed ?? 0
        remaining = d.remaining ?? 0
        m.status = `已补 ${done} 个描述，还剩 ${remaining} 个…`
        if (!d.success)
          break
      }
      m.status = ''
      ops.push({ op: 'batch_fill' })
      // 部分成功不算 ✓（假成功 #6）：补上的已经写库，结果写清楚，状态记 ✗
      if (!done && remaining)
        throw new Error(`没补上（剩 ${remaining} 个，可能站打不开或模型没返回）`)
      if (failed || remaining)
        throw new Error(`只补了 ${done} 个，失败 ${failed} 个，还剩 ${remaining} 个没补`)
      return undefined
    }
    default:
      throw new Error(`「${c.op}」没有在服务端执行，前端不代为执行，面板没有改动`)
  }
}

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms))

/** 回报执行结果，失败自动重试；仍失败则记在消息上，下次打开时补报 */
async function reportResults(m: Msg, results: ExecResult[]): Promise<boolean> {
  const id = m.proposal?.id
  if (!id)
    return false
  const ep = authEpoch
  for (let i = 0; i < 3; i++) {
    if (ep !== authEpoch)
      return false
    try {
      const r: any = await aiReportProposal(id, { results })
      if (r?.code === 0) {
        m.unreported = undefined
        return true
      }
      // 业务性拒绝（卡不存在等）重试也没用
      if (r?.code === -1)
        break
    }
    catch {}
    await sleep(800 * (i + 1))
  }
  if (ep === authEpoch)
    m.unreported = { results }
  return false
}

/** 通知首页刷新：detail.ops 让首页先就地更新（删除/移动立刻生效），随后再整表拉取校准。
 *  同时广播给同一浏览器的其它标签页（QA r4 D-6a：B 页确认后 A 页不刷新、确认按钮还能点） */
function notifyItemsChanged(ops: LiveOp[] = [], broadcast = true) {
  window.dispatchEvent(new CustomEvent('xpanel:items-changed', { detail: { source: 'ai', ops } }))
  if (broadcast)
    bcPost({ type: 'items', ops })
}

// ---------------- 跨标签页同步 ----------------
const BC_NAME = 'xpanel-ai'
let bc: BroadcastChannel | null = null
try {
  bc = typeof BroadcastChannel !== 'undefined' ? new BroadcastChannel(BC_NAME) : null
}
catch {}
function bcPost(data: any) {
  try {
    bc?.postMessage({ ...data, owner: ownerOf(authStore.token) })
  }
  catch {}
}
function onBroadcast(e: MessageEvent) {
  const d = e.data || {}
  // 只接收同一身份的消息（另一个标签页可能已经换了账号）
  if (d.owner !== ownerOf(authStore.token))
    return
  if (d.type === 'items') {
    notifyItemsChanged(Array.isArray(d.ops) ? d.ops : [], false)
  }
  else if (d.type === 'proposal' && d.id) {
    const m = msgs.value.find(x => x.proposal?.id === d.id)
    if (m && m.pstate !== 'running') {
      if (Array.isArray(d.results))
        m.results = d.results
      applyServerStatus(m, d.status)
      m.canUndo = false
      saveMsgs()
    }
    else if (!m) {
      // 本页还没有这张卡（对话缓存不同步）：按服务端会话校准一次
      syncProposalStatus()
    }
  }
}
bc?.addEventListener('message', onBroadcast)
// 另一个标签页写了对话缓存：本页跟着更新（卡片在两个标签页里都能看到），本页正在发送/执行时不动，
// 也避免本页之后用旧列表覆盖掉别的标签页刚写进去的卡（QA r5：A 页刷新后已执行的卡不见了）
function onStorage(e: StorageEvent) {
  if (e.key !== MSGS_KEY || sending.value || msgs.value.some(m => m.pstate === 'running'))
    return
  if (localStorage.getItem(OWNER_KEY) !== ownerOf(authStore.token))
    return
  msgs.value = loadMsgs()
  syncProposalStatus()
}
window.addEventListener('storage', onStorage)
function onVisible() {
  if (document.visibilityState === 'visible')
    syncProposalStatus()
}
document.addEventListener('visibilitychange', onVisible)

const STATUS_NOTICE: Record<string, string> = {
  done: '这张确认卡已执行完成',
  partial: '这张确认卡已执行（部分成功）',
  failed: '这张确认卡执行失败',
  executing: '这张卡已确认但还没回报结果（可能正在另一个窗口执行）。请稍候刷新查看；20 秒后仍未完成可以再点一次确认，已生效的条目不会重复执行。',
}
/** 按服务端 proposalStatus 校准卡片状态：非 pending 的卡不再给「确认」 */
function applyServerStatus(m: Msg, st?: string, retry = false) {
  if (!st || !m.proposal)
    return
  m.proposal.status = st
  if (st === 'pending') {
    if (m.pstate !== 'running' && m.pstate !== 'done')
      m.pstate = 'pending'
    return
  }
  if (st === 'cancelled') {
    m.pstate = 'cancelled'
    return
  }
  if (st === 'executing') {
    if (m.pstate === 'done' || m.pstate === 'running')
      return
    // 执行中：不给确认按钮；超过 20 秒仍未完成（proposalRetry）才允许再点一次（服务端会重新校验）
    m.pstate = retry ? 'pending' : 'done'
    m.notice = retry ? '这张卡执行到一半没有完成，可以再点一次确认（已生效的条目不会重复执行）' : STATUS_NOTICE.executing
    return
  }
  // done / partial / failed
  m.pstate = 'done'
  if (!m.results?.length)
    m.notice = STATUS_NOTICE[st] || `这张确认卡已处理（${st}）`
  else if (m.notice === STATUS_NOTICE.executing)
    m.notice = ''
}

let syncing = false
/** 恢复会话：补报未回报的结果，再用 /panel/ai/session 的 meta.proposalStatus 校准每张卡 */
async function syncProposalStatus() {
  if (syncing || !authStore.token || !sessionId)
    return
  const withCard = msgs.value.filter(m => m.proposal)
  if (!withCard.length)
    return
  syncing = true
  const ep = authEpoch
  try {
    for (const m of withCard) {
      if (m.unreported)
        await reportResults(m, m.unreported.results)
    }
    const res: any = await aiChatSession(sessionId)
    if (ep !== authEpoch || res?.code !== 0)
      return
    const status = new Map<string, { st: string, retry: boolean, results?: ExecResult[] }>()
    for (const r of res.data?.messages ?? []) {
      const pid = r?.meta?.proposalId
      if (pid && r.meta.proposalStatus)
        status.set(String(pid), { st: String(r.meta.proposalStatus), retry: !!r.meta.proposalRetry, results: Array.isArray(r.meta.proposalResults) ? r.meta.proposalResults : undefined })
    }
    for (const m of msgs.value) {
      const x = m.proposal ? status.get(m.proposal.id) : undefined
      if (!x || m.pstate === 'running')
        continue
      // 服务端记录的每条结果：另一个标签页确认的、刷新后，都显示 ✓/✗（QA r4 D-6b）
      if (x.results?.length && x.st !== 'pending')
        m.results = x.results.map(r => ({ index: r.index, ok: r.ok, error: r.error, undone: r.undone, undoError: (r as any).undoError }))
      applyServerStatus(m, x.st, x.retry)
    }
    saveMsgs()
  }
  catch {}
  finally {
    syncing = false
  }
}

async function confirmProposal(m: Msg) {
  const p = m.proposal
  if (!p || m.pstate !== 'pending' || !m.selected?.length)
    return
  m.pstate = 'running'
  m.notice = ''
  const ep = authEpoch
  let claim: any
  try {
    claim = await aiClaimProposal(p.id, m.selected)
  }
  catch (e: any) {
    m.pstate = 'pending'
    m.notice = `确认失败：${e?.message || '网络错误'}，可以再点一次`
    saveMsgs()
    return
  }
  if (ep !== authEpoch)
    return
  if (claim?.code !== 0) {
    // 例如另一个标签页已抢先确认：原样显示服务端文案，再按服务端状态校准（不静默复位、不静默去掉按钮）
    const lostMsg: string = claim?.msg || '确认卡已失效'
    m.pstate = 'pending'
    m.notice = lostMsg
    message.warning(lostMsg)
    await syncProposalStatus()
    // 服务端状态校准后仍以服务端给的文案为准（已取消的卡除外）
    if ((m.pstate as Msg['pstate']) !== 'cancelled')
      m.notice = lostMsg
    saveMsgs()
    return
  }
  const results: ExecResult[] = []
  const undos: Array<{ index: number, undo: Undo }> = []
  const ops: LiveOp[] = []
  for (const r of claim.data?.rejected ?? [])
    results.push({ index: r.index, ok: false, error: r.reason })
  // 新后端：添加/删除/移动/修改已由服务端在一个事务里执行（QA r4 D-5a），这里只做剩下的（新建分组、批量补描述）
  const executed: AiExecItem[] | undefined = claim.data?.executed
  const serverDone = new Set<number>()
  const changesByIndex = new Map<number, AiChange>()
  for (const c of (claim.data?.changes ?? []) as AiChange[])
    changesByIndex.set(c.index, c)
  if (Array.isArray(executed)) {
    for (const x of executed) {
      serverDone.add(x.index)
      results.push({ index: x.index, ok: x.ok, error: x.error })
      if (!x.ok)
        continue
      const c = changesByIndex.get(x.index)
      // 添加：把新站直接放进首页对应分组，不等整表刷新（服务器慢时整表刷新要几十秒，QA r5）
      const item = x.op === 'add' && x.itemId && c
        ? { id: x.itemId, title: c.title || c.url || '', url: c.url || '', description: c.description || '', itemIconGroupId: x.groupId, icon: letterIcon(c.title || '', c.url || '') }
        : undefined
      if (x.op === 'fill_icon' && x.itemId && x.iconJson) {
        // 补图标：服务端回读核对过的新图标，首页就地换上（不用刷新）
        ops.push({ op: 'patch', itemId: x.itemId, groupId: x.groupId, item: { icon: iconOf(x.iconJson) } })
        continue
      }
      ops.push({ op: x.op, itemId: x.itemId, groupId: x.groupId, fromGroupId: x.fromGroupId, item })
      // 新站的真图标由服务端后台补抓（只改 icon_json）；原来前端 fillFavicon 整条覆盖会清空内网地址/备注等
    }
    if (executed.some(x => x.ok)) {
      const pid = p.id
      undos.push({ index: -1, undo: async () => {
        const r: any = await aiUndoProposal(pid)
        if (r?.code !== 0)
          throw new Error(r?.msg || '撤销失败')
        const failed: string[] = []
        for (const u of r.data?.results ?? []) {
          const mine = m.results?.find(x => x.index === u.index)
          if (!mine || !mine.ok)
            continue
          mine.undone = !!u.undone
          mine.undoError = u.undone ? undefined : (u.undoError || '没有撤回来')
          if (!u.undone)
            failed.push(mine.undoError!)
        }
        if (failed.length)
          throw new Error(`有 ${failed.length} 条没撤回来：${[...new Set(failed)].join('；')}`)
      } })
    }
  }
  m.cancelApply = false
  for (const c of (claim.data?.changes ?? []) as AiChange[]) {
    if (serverDone.has(c.index))
      continue
    // v3.5 #5：点了停止 → 剩下的条目不再执行，明确标成“未执行”
    if (m.cancelApply) {
      results.push({ index: c.index, ok: false, error: '已停止，未执行' })
      continue
    }
    try {
      const undo = await execChange(c, m, ops)
      results.push({ index: c.index, ok: true })
      if (undo)
        undos.push({ index: c.index, undo })
    }
    catch (e: any) {
      results.push({ index: c.index, ok: false, error: e?.message || '失败' })
    }
  }
  // v3.4：选中的每一条都必须有结果；服务端没返回的记为失败（QA P0：部分生效却显示全部成功）
  for (const idx of m.selected ?? []) {
    if (!results.some(r => r.index === idx))
      results.push({ index: idx, ok: false, error: '没有拿到这一条的执行结果，请刷新核对' })
  }
  m.status = ''
  m.results = results
  m.pstate = 'done'
  if (m.cancelApply)
    m.notice = '已停止：已完成的条目保留（见 ✓），没执行的标为“未执行”'
  m.cancelApply = false
  if (claim.data?.status === 'partial' || claim.data?.status === 'failed')
    m.notice = claim.data.status === 'partial' ? '只有部分条目生效，失败的条目见上面的 ✗' : '这张卡没有任何条目生效'
  // 先落盘：即使回报还没成功就刷新，也不会把已执行的卡复活成「确认」
  saveMsgs()
  // 无论成败都通知首页刷新（失败也可能部分写库），所有标签页同步
  notifyItemsChanged(ops)
  const okN = results.filter(r => r.ok).length
  if (!results.length)
    message.warning('没有可执行的条目')
  else if (okN === results.length)
    message.success(`完成 ${okN} 项`)
  else
    message.warning(`完成 ${okN} 项，失败 ${results.length - okN} 项`)
  if (undos.length) {
    undoMap.set(m.proposal!, undos)
    m.canUndo = true
    clearTimeout(undoTimer)
    undoTimer = setTimeout(() => { m.canUndo = false }, 10000)
  }
  // 全部由服务端执行时，服务端已经记好结果和状态，不用再回报
  const needReport = !Array.isArray(executed) || results.some(r => !serverDone.has(r.index) && !(claim.data?.rejected ?? []).some((x: any) => x.index === r.index))
  if (needReport) {
    const reported = await reportResults(m, results)
    if (!reported && ep === authEpoch)
      m.notice = '结果暂时没回报到服务器，稍后会自动补报'
  }
  bcPost({ type: 'proposal', id: p.id, status: claim.data?.status || 'done', results })
  saveMsgs()
  scrollBottom()
}

async function undoProposal(m: Msg) {
  const undos = m.proposal ? undoMap.get(m.proposal) : undefined
  m.canUndo = false
  if (!undos?.length)
    return
  // 撤销只认服务端回读核对的结果：全部撤回才说「已撤销」，没撤回的逐条写清原因（原来无条件提示「已撤销」）
  let failMsg = ''
  for (const u of [...undos].reverse()) {
    try {
      await u.undo()
    }
    catch (e: any) {
      failMsg = e?.message || '撤销失败，面板没有变化'
    }
  }
  notifyItemsChanged()
  if (m.proposal)
    bcPost({ type: 'proposal', id: m.proposal.id, status: m.proposal.status || 'done', results: m.results })
  if (failMsg) {
    m.notice = `撤销没有全部完成：${failMsg}`
    message.error(m.notice)
  }
  else {
    message.success('已撤销')
  }
  saveMsgs()
}

async function cancelProposal(m: Msg) {
  if (!m.proposal || m.pstate !== 'pending')
    return
  m.pstate = 'cancelled'
  // 取消失败要说清楚（原来 .catch 静默，卡片显示已取消、服务端仍是待确认）
  let okCancel = false
  try {
    const r: any = await aiReportProposal(m.proposal.id, { cancelled: true })
    okCancel = r?.code === 0
  }
  catch {}
  if (!okCancel) {
    m.pstate = 'pending'
    m.notice = '取消没有同步到服务器（网络或登录问题），卡片仍是待确认，可以再点一次取消'
    message.error(m.notice)
  }
  saveMsgs()
}

function toggle(m: Msg, index: number, on: boolean) {
  const set = new Set(m.selected ?? [])
  on ? set.add(index) : set.delete(index)
  m.selected = [...set]
}
function resultOf(m: Msg, index: number) {
  return m.results?.find(r => r.index === index)
}

onBeforeUnmount(() => {
  window.removeEventListener('xpanel:ai-ask', onAiAsk)
  window.removeEventListener(AUTH_ACTIVE_SESSION_CHANGED_EVENT, resetForAuthChange)
  document.removeEventListener('visibilitychange', onVisible)
  window.removeEventListener('storage', onStorage)
  bc?.removeEventListener('message', onBroadcast)
  try {
    bc?.close()
  }
  catch {}
  abortCtrl?.abort()
  clearInterval(elapsedTimer)
  clearTimeout(undoTimer)
})
</script>

<template>
  <div class="ai-chat-root">
    <button v-if="!open" class="ai-chat-fab" title="AI 助手（可拖动）" :style="fabPos ? { left: fabPos.x + 'px', top: fabPos.y + 'px', right: 'auto', bottom: 'auto' } : {}" @pointerdown="fabPointerDown" @click="fabClick">
      AI
    </button>
    <div v-else class="ai-chat-panel" :style="panelPos ? { left: panelPos.x + 'px', top: panelPos.y + 'px', right: 'auto', bottom: 'auto', transform: 'none' } : {}">
      <div class="ai-chat-head" title="按住拖动" @pointerdown="panelPointerDown">
        <span>AI 助手</span>
        <span class="ai-chat-head-btns">
          <button v-if="authStore.token" class="ai-chat-close" title="历史对话" @click="toggleHistory">
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9" /><polyline points="12 7 12 12 15 14" /></svg>
          </button>
          <button class="ai-chat-close" title="新对话（旧对话保存在历史里）" @click="resetChat">
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12a9 9 0 1 0 2.6-6.4" /><polyline points="3 4 3 9 8 9" /></svg>
          </button>
          <button class="ai-chat-close" @click="open = false">
            ✕
          </button>
        </span>
      </div>
      <div v-if="showHistory" class="ai-chat-history">
        <div class="ai-chat-history-head">
          历史对话
        </div>
        <div v-if="historyLoading" class="ai-chat-history-empty">
          加载中…
        </div>
        <div v-else-if="!sessions.length" class="ai-chat-history-empty">
          还没有历史对话
        </div>
        <div v-for="h in sessions" v-else :key="h.id" class="ai-chat-history-row" :class="{ cur: h.id === currentSid }">
          <button class="ai-chat-history-open" @click="loadSession(h.id)">
            <span class="ai-chat-history-title">{{ h.title }}</span>
            <span class="ai-chat-history-meta">{{ timeOf(h.updatedAt) }} · {{ h.count }} 条</span>
          </button>
          <button class="ai-chat-history-del" title="删除这段对话" @click="deleteSession(h.id)">
            ✕
          </button>
        </div>
      </div>
      <div ref="listRef" class="ai-chat-list">
        <div v-for="(m, i) in msgs" :key="m.id || i" class="ai-chat-row" :class="m.role">
          <div class="ai-chat-bubble">
            <div v-if="m.role === 'user'" class="ai-chat-text user-text">
              {{ m.content }}
            </div>
            <!-- renderMarkdown 先整体转义再加有限格式，只放行 http(s) 链接 -->
            <!-- eslint-disable-next-line vue/no-v-html -->
            <div v-else-if="m.content" class="ai-chat-text ai-md" v-html="renderMarkdown(m.content, { streaming: m.streaming })" />
            <div v-if="m.streaming && m.status" class="ai-chat-status">
              {{ m.status }}… {{ elapsed }}s
            </div>
            <div v-else-if="m.status" class="ai-chat-status">
              {{ m.status }}
            </div>

            <div v-if="m.sites && m.sites.length" class="ai-chat-hits">
              <a v-for="h in m.sites" :key="h.id" :href="h.url" target="_blank" rel="noopener noreferrer" class="ai-chat-hit">
                <span class="ai-chat-hit-title">{{ h.title }}</span>
                <span class="ai-chat-hit-group">{{ h.groupName }}</span>
              </a>
            </div>

            <div v-if="m.proposal" class="ai-chat-action">
              <div class="ai-chat-action-title">
                {{ m.proposal.summary }}
              </div>
              <div v-for="c in m.proposal.changes" :key="c.index" class="ai-chat-change" :class="c.op">
                <NCheckbox
                  v-if="m.pstate === 'pending' && m.proposal.changes.length > 1"
                  size="small"
                  :checked="m.selected?.includes(c.index)"
                  @update:checked="(v: boolean) => toggle(m, c.index, v)"
                />
                <span class="ai-chat-change-text">{{ c.text }}</span>
                <span v-if="resultOf(m, c.index)" class="ai-chat-change-res" :class="{ bad: !resultOf(m, c.index)!.ok }">
                  {{ resultOf(m, c.index)!.undone ? '已撤销' : resultOf(m, c.index)!.undoError ? `✓（撤销失败：${resultOf(m, c.index)!.undoError}）` : resultOf(m, c.index)!.ok ? '✓' : `✗ ${resultOf(m, c.index)!.error || ''}` }}
                </span>
              </div>
              <div v-if="m.notice" class="ai-chat-notice">
                {{ m.notice }}
              </div>
              <div v-if="m.pstate === 'pending' || m.pstate === 'running'" class="ai-chat-action-btns">
                <NButton size="small" type="primary" :loading="m.pstate === 'running'" :disabled="!m.selected?.length" @click="confirmProposal(m)">
                  确认{{ m.proposal.changes.length > 1 ? `（${m.selected?.length ?? 0} 项）` : '' }}
                </NButton>
                <NButton v-if="m.pstate === 'running'" size="small" :disabled="m.cancelApply" @click="m.cancelApply = true">
                  {{ m.cancelApply ? '正在停止…' : '停止' }}
                </NButton>
                <NButton v-else size="small" @click="cancelProposal(m)">
                  取消
                </NButton>
              </div>
              <div v-else-if="m.pstate === 'cancelled'" class="ai-chat-done muted">
                已取消
              </div>
              <div v-else-if="m.pstate === 'done' && !m.results?.length && !m.notice" class="ai-chat-done muted">
                已处理
              </div>
              <div v-if="m.canUndo" class="ai-chat-action-btns">
                <NButton size="small" @click="undoProposal(m)">
                  撤销（10 秒内）
                </NButton>
              </div>
            </div>
            <!-- v3.4：复制/重试对所有回答都显示（原来只在带确认卡的回答里有） -->
            <div v-if="m.role === 'assistant' && m.content && !m.streaming && !m.greeting" class="ai-chat-action-btns ai-chat-msg-tools">
              <button class="ai-chat-mini" @click="copyMsg(m.content, m.id || m.content)">
                {{ copiedId === (m.id || m.content) ? '已复制' : '复制' }}
              </button>
              <button v-if="i === msgs.length - 1 && !sending" class="ai-chat-mini" @click="retryLast">
                重试
              </button>
            </div>
          </div>
        </div>
      </div>
      <div v-if="authStore.token" class="ai-chat-chips-row">
        <div ref="chipsEl" class="ai-chat-chips" @scroll.passive="updateChipArrows" @wheel="onChipsWheel">
          <button v-for="q in ['健康报告','检测死链','查重','帮我整理']" :key="q" @click="input = q; send()">{{ q }}</button>
          <!-- v3.5 #35：回收站入口（系统设置里也有） -->
          <button @click="openTrash">回收站</button>
        </div>
        <div v-if="chipsLeft || chipsRight" class="ai-chat-chips-nav">
          <button type="button" aria-label="向左" :disabled="!chipsLeft" @click="scrollChips(-1)">‹</button>
          <button type="button" aria-label="向右" :disabled="!chipsRight" @click="scrollChips(1)">›</button>
        </div>
      </div>
      <div v-if="queued" class="ai-chat-queued">
        已排队：「{{ queued.length > 24 ? `${queued.slice(0, 24)}…` : queued }}」，当前回答结束后自动发送
        <button class="ai-chat-mini" @click="queued = ''">取消排队</button>
      </div>
      <div class="ai-chat-input" @mousemove="onGlowMove" @mouseleave="onGlowLeave">
        <NInput
          v-model:value="input" type="textarea" :autosize="{ minRows: 2, maxRows: 4 }"
          :placeholder="authStore.token ? '找站、贴网址添加、整理收藏…' : '找站、聊天、联网搜站…'" :maxlength="2000" show-count
          @keydown.enter.exact.prevent="send"
        />
        <NButton v-if="sending" @click="abortCtrl?.abort()">停止</NButton>
        <NButton type="primary" :secondary="sending" @click="send">
          {{ sending ? '排队' : '发送' }}
        </NButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ai-chat-root { position: fixed; inset: 0; z-index: 2000; pointer-events: none; }
.ai-chat-root > * { pointer-events: auto; }
.ai-chat-fab {
  position: fixed; left: 24px; bottom: 88px; touch-action: none; user-select: none;
  width: 52px; height: 52px; border-radius: 50%; cursor: grab; opacity: .72;
  background: linear-gradient(135deg, rgba(124,92,255,.45), rgba(0,180,162,.45));
  backdrop-filter: blur(14px) saturate(160%); -webkit-backdrop-filter: blur(14px) saturate(160%);
  border: 1px solid rgba(255,255,255,.45); color: #fff;
  font-weight: 700; font-size: 16px; letter-spacing: .5px;
  box-shadow: 0 8px 28px rgba(60,40,160,.35), inset 0 1px 0 rgba(255,255,255,.5);
  transition: transform .18s ease, box-shadow .18s ease;
}
.ai-chat-fab:hover { transform: translateY(-2px) scale(1.04); box-shadow: 0 12px 34px rgba(60,40,160,.45), inset 0 1px 0 rgba(255,255,255,.5); }
.ai-chat-panel {
  position: fixed; left: 24px; bottom: 88px;
  width: min(400px, calc(100vw - 32px)); height: min(560px, calc(100dvh - 140px));
  display: flex; flex-direction: column; border-radius: 20px; overflow: hidden;
  background: linear-gradient(160deg, rgba(255,255,255,.34), rgba(255,255,255,.18));
  backdrop-filter: blur(14px) saturate(160%); -webkit-backdrop-filter: blur(14px) saturate(160%);
  border: 1px solid rgba(255,255,255,.55);
  box-shadow: 0 18px 50px rgba(30,30,60,.32), inset 0 1px 0 rgba(255,255,255,.6);
  color: #1c2430;
  animation: ai-chat-in .22s ease;
}
@keyframes ai-chat-in { from { opacity: 0; transform: translateY(10px) scale(.98); } to { opacity: 1; transform: none; } }
.ai-chat-head {
  cursor: grab; touch-action: none; user-select: none;
  display: flex; justify-content: space-between; align-items: center;
  padding: 13px 16px; font-weight: 650; font-size: 15px;
  background: linear-gradient(120deg, rgba(124,92,255,.28), rgba(0,180,162,.24));
  border-bottom: 1px solid rgba(255,255,255,.45);
}
.ai-chat-head-btns { display: flex; gap: 8px; align-items: center; }
.ai-chat-close {
  background: rgba(255,255,255,.35); border: 1px solid rgba(255,255,255,.5);
  width: 26px; height: 26px; border-radius: 50%; cursor: pointer; font-size: 12px; color: inherit;
  display: grid; place-items: center; transition: background .15s ease;
}
.ai-chat-close:hover { background: rgba(255,255,255,.6); }
.ai-chat-list { flex: 1; overflow-y: auto; padding: 14px; display: flex; flex-direction: column; gap: 10px; scrollbar-width: thin; }
.ai-chat-row { display: flex; }
.ai-chat-row.user { justify-content: flex-end; }
.ai-chat-bubble {
  max-width: 86%; padding: 10px 13px; border-radius: 16px; font-size: 14px; line-height: 1.6;
  background: rgba(255,255,255,.42); border: 1px solid rgba(255,255,255,.5);
  box-shadow: 0 3px 12px rgba(30,30,60,.08);
  white-space: pre-wrap; word-break: break-word;
}
.ai-chat-row.user .ai-chat-bubble {
  background: linear-gradient(135deg, rgba(124,92,255,.85), rgba(0,180,162,.85));
  border-color: rgba(255,255,255,.35); color: #fff;
  box-shadow: 0 4px 16px rgba(80,60,200,.3);
}
.ai-chat-hits { margin-top: 8px; display: flex; flex-direction: column; gap: 6px; }
.ai-chat-hit {
  display: flex; justify-content: space-between; gap: 8px; padding: 7px 10px;
  border-radius: 10px; background: rgba(255,255,255,.5); border: 1px solid rgba(255,255,255,.55);
  text-decoration: none; color: inherit; transition: background .15s ease, transform .15s ease;
}
.ai-chat-hit:hover { background: rgba(255,255,255,.8); transform: translateX(2px); }
.ai-chat-hit-group { opacity: .6; font-size: 12px; white-space: nowrap; }
.ai-chat-action {
  margin-top: 8px; padding: 10px 11px; border-radius: 12px;
  border: 1px solid rgba(124,92,255,.45); background: rgba(124,92,255,.12);
}
.ai-chat-action-btns { margin-top: 8px; display: flex; gap: 8px; }
.ai-chat-done { margin-top: 6px; color: #00876f; font-size: 13px; font-weight: 600; }
.ai-chat-queued { padding: 4px 10px 0; font-size: 12px; opacity: .75; display: flex; gap: 8px; align-items: center; }
.ai-chat-chips { display:flex; gap:6px; flex-wrap:nowrap; overflow-x:auto; scrollbar-width:none; flex:1; min-width:0; } .ai-chat-chips::-webkit-scrollbar { display:none; } .ai-chat-chips button { flex:0 0 auto; white-space:nowrap; } .ai-chat-chips button { border:1px solid rgba(124,92,255,.4); background:rgba(124,92,255,.12); color:inherit; border-radius:999px; padding:3px 10px; font-size:12px; cursor:pointer; }
.ai-chat-input {
  display: flex; gap: 8px; padding: 11px 12px; align-items: flex-end;
  border-top: 1px solid rgba(255,255,255,.45);
  background: rgba(255,255,255,.28);
}
@media (max-width: 640px) {
  .ai-chat-panel {
    left: 50%; top: 50%; bottom: auto; transform: translate(-50%, -50%);
    width: calc(100vw - 28px); height: min(72dvh, 620px);
  }
  .ai-chat-input :deep(textarea) { min-height: 52px; }
}
@media (prefers-color-scheme: dark) {
  .ai-chat-panel {
    background: linear-gradient(160deg, rgba(28,30,44,.62), rgba(28,30,44,.45));
    border-color: rgba(255,255,255,.18); color: #eef1f6;
    box-shadow: 0 18px 50px rgba(0,0,0,.5), inset 0 1px 0 rgba(255,255,255,.14);
  }
  .ai-chat-bubble { background: rgba(255,255,255,.1); border-color: rgba(255,255,255,.14); }
  .ai-chat-hit { background: rgba(255,255,255,.08); border-color: rgba(255,255,255,.12); }
  .ai-chat-hit:hover { background: rgba(255,255,255,.16); }
  .ai-chat-chips { display:flex; gap:6px; flex-wrap:nowrap; overflow-x:auto; scrollbar-width:none; flex:1; min-width:0; } .ai-chat-chips::-webkit-scrollbar { display:none; } .ai-chat-chips button { flex:0 0 auto; white-space:nowrap; } .ai-chat-chips button { border:1px solid rgba(124,92,255,.4); background:rgba(124,92,255,.12); color:inherit; border-radius:999px; padding:3px 10px; font-size:12px; cursor:pointer; }
.ai-chat-input { background: rgba(255,255,255,.05); border-top-color: rgba(255,255,255,.12); }
  .ai-chat-head-btns { display: flex; gap: 8px; align-items: center; }
.ai-chat-close { background: rgba(255,255,255,.1); border-color: rgba(255,255,255,.18); }
}
/* v3.4：历史对话、表格、消息工具条 */
.ai-chat-history { max-height: 45%; overflow-y: auto; padding: 8px 10px; border-bottom: 1px solid rgba(255,255,255,.45); background: rgba(255,255,255,.22); }
.ai-chat-history-head { font-size: 12px; font-weight: 650; opacity: .7; margin-bottom: 6px; }
.ai-chat-history-empty { font-size: 12.5px; opacity: .6; padding: 6px 0; }
.ai-chat-history-row { display: flex; align-items: center; gap: 6px; border-radius: 10px; }
.ai-chat-history-row.cur { background: rgba(124,92,255,.14); }
.ai-chat-history-open { flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start; gap: 1px; padding: 5px 8px; border: 0; background: none; color: inherit; cursor: pointer; text-align: left; border-radius: 10px; }
.ai-chat-history-open:hover { background: rgba(255,255,255,.4); }
.ai-chat-history-title { font-size: 13px; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-chat-history-meta { font-size: 11px; opacity: .55; }
.ai-chat-history-del { border: 0; background: none; color: inherit; opacity: .45; cursor: pointer; font-size: 11px; padding: 4px; }
.ai-chat-history-del:hover { opacity: .9; }
.ai-chat-msg-tools { margin-top: 6px; }
.ai-chat-mini { border: 1px solid rgba(124,92,255,.35); background: rgba(124,92,255,.08); color: inherit; border-radius: 999px; padding: 1px 9px; font-size: 11.5px; cursor: pointer; opacity: .8; }
.ai-chat-mini:hover { opacity: 1; }
.ai-md :deep(.ai-md-table) { overflow-x: auto; margin: 6px 0; }
.ai-md :deep(table) { border-collapse: collapse; font-size: 12.5px; min-width: 100%; }
.ai-md :deep(th), .ai-md :deep(td) { border: 1px solid rgba(124,92,255,.25); padding: 4px 7px; text-align: left; vertical-align: top; }
.ai-md :deep(th) { background: rgba(124,92,255,.1); font-weight: 650; }
/* v2 新增 */
.ai-chat-row.assistant .ai-chat-bubble { white-space: normal; }
.ai-chat-text.user-text { white-space: pre-wrap; }
.ai-md :deep(p) { margin: 0 0 6px; }
.ai-md :deep(p:last-child) { margin-bottom: 0; }
.ai-md :deep(ul), .ai-md :deep(ol) { margin: 4px 0 6px; padding-left: 20px; }
.ai-md :deep(li) { margin: 2px 0; }
.ai-md :deep(code) { font-size: 12.5px; padding: 1px 5px; border-radius: 5px; background: rgba(124,92,255,.12); }
.ai-md :deep(pre) { margin: 6px 0; padding: 8px 10px; border-radius: 10px; overflow-x: auto; background: rgba(20,24,40,.08); }
.ai-md :deep(pre code) { background: none; padding: 0; }
.ai-md :deep(.ai-md-link) { color: #7c6cff; text-decoration: underline; word-break: break-all; }
.ai-chat-status { margin-top: 4px; font-size: 12px; opacity: .65; }
.ai-chat-action-title { font-weight: 600; margin-bottom: 6px; }
.ai-chat-change { display: flex; align-items: flex-start; gap: 6px; padding: 3px 0; font-size: 13px; }
.ai-chat-change.delete .ai-chat-change-text { color: #c0392b; }
.ai-chat-change-text { flex: 1; }
.ai-chat-change-res { color: #00876f; font-size: 12px; white-space: nowrap; }
.ai-chat-change-res.bad { color: #c0392b; white-space: normal; }
.ai-chat-done.muted { color: inherit; opacity: .6; }
.ai-chat-notice { margin-top: 6px; font-size: 12.5px; line-height: 1.5; color: #b35c00; }
@media (prefers-color-scheme: dark) {
  .ai-md :deep(pre) { background: rgba(255,255,255,.08); }
  .ai-chat-change.delete .ai-chat-change-text { color: #ff8a80; }
}

.ai-chat-chips-row { display:flex; align-items:center; gap:8px; padding:6px 12px 0; }
.ai-chat-chips-nav { display:flex; gap:4px; flex:0 0 auto; }
.ai-chat-chips-nav button { width:24px; height:24px; border-radius:50%; border:1px solid rgba(124,92,255,.35); background:rgba(124,92,255,.14); color:inherit; cursor:pointer; line-height:1; font-size:15px; }
.ai-chat-chips-nav button:disabled { opacity:.3; cursor:default; }
.ai-chat-input { position:relative; margin:8px 10px 10px; border-radius:16px; border:1px solid rgba(255,255,255,.4); border-top:1px solid rgba(255,255,255,.4); background: radial-gradient(220px circle at var(--mx,50%) var(--my,50%), rgba(255,255,255,calc(.22 * var(--glow,0))), transparent 70%), rgba(255,255,255,.28); box-shadow: inset 0 1px 0 rgba(255,255,255,.5); transition: border-color .2s; }
.ai-chat-input::before { content:''; position:absolute; inset:-1px; border-radius:inherit; padding:1px; pointer-events:none; background: radial-gradient(160px circle at var(--mx,50%) var(--my,50%), rgba(255,255,255,calc(.9 * var(--glow,0))), transparent 70%); -webkit-mask: linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0); -webkit-mask-composite: xor; mask-composite: exclude; }
.ai-chat-input > * { position:relative; }
@media (prefers-color-scheme: dark) {
  .ai-chat-input { border-color: rgba(255,255,255,.14); background: radial-gradient(220px circle at var(--mx,50%) var(--my,50%), rgba(255,255,255,calc(.1 * var(--glow,0))), transparent 70%), rgba(255,255,255,.05); box-shadow: inset 0 1px 0 rgba(255,255,255,.12); }
  .ai-chat-input::before { background: radial-gradient(160px circle at var(--mx,50%) var(--my,50%), rgba(255,255,255,calc(.55 * var(--glow,0))), transparent 70%); }
}
@media (hover: none) { .ai-chat-input::before { display:none; } }
</style>
