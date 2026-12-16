<script setup lang="ts">
import { nextTick, ref } from 'vue'
import { NButton, NInput, useMessage } from 'naive-ui'
import { aiChatBrief, aiChatStream } from '@/api/panel/aiChat'
import type { AiChatAction, AiChatHit } from '@/api/panel/aiChat'
import { batchGenerateDescriptions, deletes, edit, getSiteFavicon, moveBatch } from '@/api/panel/itemIcon'
import { useAuthStore } from '@/store'

const authStore = useAuthStore()
const message = useMessage()
const open = ref(false)
const input = ref('')
const sending = ref(false)
const elapsed = ref(0)
const progressText = ref('思考中')
let elapsedTimer: ReturnType<typeof setInterval> | undefined
const listRef = ref<HTMLElement | null>(null)

interface Msg {
  role: 'user' | 'assistant'
  content: string
  hits?: AiChatHit[]
  action?: AiChatAction | null
  actionDone?: string
}
const GREETING = '你好，我是面板 AI。可以问我找站（比如「有没有处理图片的站」）、贴网址让我添加、或让我移动/删除某个站，动手前会先请你确认。'
function loadMsgs(): Msg[] {
  try {
    const raw = localStorage.getItem('xpanel-ai-chat')
    if (raw) {
      const arr = JSON.parse(raw)
      if (Array.isArray(arr) && arr.length)
        return arr.slice(-30)
    }
  }
  catch {}
  return [{ role: 'assistant', content: GREETING }]
}
const msgs = ref<Msg[]>(loadMsgs())
function saveMsgs() {
  try {
    localStorage.setItem('xpanel-ai-chat', JSON.stringify(msgs.value.slice(-30).map(m => ({ role: m.role, content: m.content, hits: m.hits }))))
  }
  catch {}
}
let briefLoaded = false
async function loadBrief() {
  if (briefLoaded)
    return
  briefLoaded = true
  try {
    const res: any = await aiChatBrief()
    if (res.code === 0 && res.data) {
      const b = res.data
      const notes: string[] = []
      if (b.duplicates)
        notes.push(`${b.duplicates} 组重复站`)
      if (b.noDescription)
        notes.push(`${b.noDescription} 个站没描述`)
      if (b.noIcon)
        notes.push(`${b.noIcon} 个站没图标`)
      if (notes.length && msgs.value.length <= 1)
        msgs.value.push({ role: 'assistant', content: `顺带提醒：你的 ${b.total} 个收藏里有 ${notes.join('、')}。说「帮我整理」我列清单给你确认。` })
    }
  }
  catch {}
}

function scrollBottom() {
  nextTick(() => {
    if (listRef.value)
      listRef.value.scrollTop = listRef.value.scrollHeight
  })
}

async function send() {
  const text = input.value.trim()
  if (!text || sending.value)
    return
  input.value = ''
  msgs.value.push({ role: 'user', content: text })
  sending.value = true
  elapsed.value = 0
  elapsedTimer = setInterval(() => elapsed.value++, 1000)
  scrollBottom()
  try {
    const history = msgs.value
      .filter(m => m.content)
      .slice(-12)
      .map(m => ({ role: m.role, content: m.content }))
    const lastHits = [...msgs.value].reverse().find(m => m.hits?.length)?.hits ?? []
    progressText.value = '思考中'
    const data = await aiChatStream(history, lastHits, (t) => { progressText.value = t })
    msgs.value.push({
      role: 'assistant',
      content: data.reply,
      hits: data.hits?.filter(h => h.score > 0.45).slice(0, 6),
      action: data.action,
    })
    saveMsgs()
  }
  catch (e: any) {
    msgs.value.push({ role: 'assistant', content: `请求失败：${e?.message || e}` })
  }
  finally {
    sending.value = false
    clearInterval(elapsedTimer)
    scrollBottom()
  }
}

async function confirmAction(m: Msg) {
  const a = m.action
  if (!a)
    return
  try {
    if (a.type === 'add_item') {
      // 添加前先拉站点 LOGO（与手动添加同一接口），拿不到才留空
      let iconSrc = ''
      try {
        const fav: any = await getSiteFavicon(a.url || '')
        if (fav.code === 0 && fav.data?.iconUrl)
          iconSrc = fav.data.iconUrl
      }
      catch {}
      const res: any = await edit({
        id: 0,
        title: a.title || a.url || '',
        url: a.url || '',
        description: a.description || '',
        itemIconGroupId: a.groupId || 0,
        icon: { itemType: 2, src: iconSrc, text: '', backgroundColor: '#00000000', scale: 0 },
      } as any)
      if (res.code !== 0)
        throw new Error(res.msg || '添加失败')
      m.actionDone = `已添加《${a.title}》到「${a.groupName}」`
    }
    else if (a.type === 'batch_fill') {
      message.info('正在批量补描述，一批 20 个，请稍等…')
      const res: any = await batchGenerateDescriptions()
      if (res.code !== 0)
        throw new Error(res.msg || '批量补描述失败')
      const d = res.data || {}
      m.actionDone = `本批补了 ${d.success ?? 0} 个描述${d.failed ? `，失败 ${d.failed} 个` : ''}${d.remaining ? `，还剩 ${d.remaining} 个没描述，再说一次「批量处理」继续` : '，全部补完了'}`
    }
    else if (a.type === 'delete_item' && a.itemId) {
      const res: any = await deletes([a.itemId])
      if (res.code !== 0)
        throw new Error(res.msg || '删除失败')
      m.actionDone = `已删除《${a.itemTitle}》`
    }
    else if (a.type === 'move_item' && a.itemId && a.groupId) {
      const res: any = await moveBatch([a.itemId], a.groupId)
      if (res.code !== 0)
        throw new Error(res.msg || '移动失败')
      m.actionDone = `已把《${a.itemTitle}》移到「${a.groupName}」`
    }
    m.action = null
    window.dispatchEvent(new Event('xpanel:items-changed'))
    message.success(m.actionDone || '已完成')
  }
  catch (e: any) {
    message.error(e?.message || '操作失败')
  }
  scrollBottom()
}

function actionText(a: AiChatAction) {
  if (a.type === 'add_item')
    return `添加《${a.title || a.url}》到分组「${a.groupName}」${a.description ? `，描述：${a.description}` : ''}`
  if (a.type === 'batch_fill')
    return '批量补描述：一批 20 个，确认后开始'
  if (a.type === 'delete_item')
    return `删除《${a.itemTitle}》`
  return `把《${a.itemTitle}》移到分组「${a.groupName}」`
}
</script>

<template>
  <div v-if="authStore.token" class="ai-chat-root">
    <button v-if="!open" class="ai-chat-fab" title="AI 助手" @click="open = true; loadBrief(); scrollBottom()">
      AI
    </button>
    <div v-else class="ai-chat-panel">
      <div class="ai-chat-head">
        <span>AI 助手</span>
        <button class="ai-chat-close" title="清空对话" @click="msgs = [{ role: 'assistant', content: GREETING }]; saveMsgs()">清</button>
        <button class="ai-chat-close" @click="open = false">
          ✕
        </button>
      </div>
      <div ref="listRef" class="ai-chat-list">
        <div v-for="(m, i) in msgs" :key="i" class="ai-chat-row" :class="m.role">
          <div class="ai-chat-bubble">
            <div class="ai-chat-text">
              {{ m.content }}
            </div>
            <div v-if="m.hits && m.hits.length" class="ai-chat-hits">
              <a
                v-for="h in m.hits" :key="h.id" :href="h.url" target="_blank" rel="noopener"
                class="ai-chat-hit"
              >
                <span class="ai-chat-hit-title">{{ h.title }}</span>
                <span class="ai-chat-hit-group">{{ h.groupName }}</span>
              </a>
            </div>
            <div v-if="m.action" class="ai-chat-action">
              <div>{{ actionText(m.action) }}</div>
              <div class="ai-chat-action-btns">
                <NButton size="small" type="primary" @click="confirmAction(m)">
                  确认
                </NButton>
                <NButton size="small" @click="m.action = null">
                  取消
                </NButton>
              </div>
            </div>
            <div v-if="m.actionDone" class="ai-chat-done">
              ✓ {{ m.actionDone }}
            </div>
          </div>
        </div>
        <div v-if="sending" class="ai-chat-row assistant">
          <div class="ai-chat-bubble">
            {{ progressText }}… {{ elapsed }}s
          </div>
        </div>
      </div>
      <div class="ai-chat-input">
        <NInput
          v-model:value="input" type="textarea" :autosize="{ minRows: 1, maxRows: 4 }"
          placeholder="找站、贴网址添加、或让我移动/删除…"
          @keydown.enter.exact.prevent="send"
        />
        <NButton type="primary" :loading="sending" @click="send">
          发送
        </NButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ai-chat-root { position: fixed; left: 24px; bottom: 88px; z-index: 2000; }
.ai-chat-fab {
  width: 52px; height: 52px; border-radius: 50%; cursor: pointer;
  background: linear-gradient(135deg, rgba(124,92,255,.75), rgba(0,180,162,.75));
  backdrop-filter: blur(14px) saturate(160%); -webkit-backdrop-filter: blur(14px) saturate(160%);
  border: 1px solid rgba(255,255,255,.45); color: #fff;
  font-weight: 700; font-size: 16px; letter-spacing: .5px;
  box-shadow: 0 8px 28px rgba(60,40,160,.35), inset 0 1px 0 rgba(255,255,255,.5);
  transition: transform .18s ease, box-shadow .18s ease;
}
.ai-chat-fab:hover { transform: translateY(-2px) scale(1.04); box-shadow: 0 12px 34px rgba(60,40,160,.45), inset 0 1px 0 rgba(255,255,255,.5); }
.ai-chat-panel {
  width: min(400px, calc(100vw - 32px)); height: min(560px, calc(100vh - 140px));
  display: flex; flex-direction: column; border-radius: 20px; overflow: hidden;
  background: linear-gradient(160deg, rgba(255,255,255,.55), rgba(255,255,255,.32));
  backdrop-filter: blur(22px) saturate(170%); -webkit-backdrop-filter: blur(22px) saturate(170%);
  border: 1px solid rgba(255,255,255,.55);
  box-shadow: 0 18px 50px rgba(30,30,60,.32), inset 0 1px 0 rgba(255,255,255,.6);
  color: #1c2430;
  animation: ai-chat-in .22s ease;
}
@keyframes ai-chat-in { from { opacity: 0; transform: translateY(10px) scale(.98); } to { opacity: 1; transform: none; } }
.ai-chat-head {
  display: flex; justify-content: space-between; align-items: center;
  padding: 13px 16px; font-weight: 650; font-size: 15px;
  background: linear-gradient(120deg, rgba(124,92,255,.28), rgba(0,180,162,.24));
  border-bottom: 1px solid rgba(255,255,255,.45);
}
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
  background: rgba(255,255,255,.55); border: 1px solid rgba(255,255,255,.6);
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
.ai-chat-input {
  display: flex; gap: 8px; padding: 11px 12px; align-items: flex-end;
  border-top: 1px solid rgba(255,255,255,.45);
  background: rgba(255,255,255,.28);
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
  .ai-chat-input { background: rgba(255,255,255,.05); border-top-color: rgba(255,255,255,.12); }
  .ai-chat-close { background: rgba(255,255,255,.1); border-color: rgba(255,255,255,.18); }
}
</style>
