<script setup lang="ts">
// 待整理卡 + 回收站。后台管家攒下的问题在这里一次勾选处理；删除都是软删，30 天内可恢复。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { NButton, NCheckbox, NInput, NModal, NTabPane, NTabs, useDialog, useMessage } from 'naive-ui'
import { invalidateIndex, smartApply, smartDismiss, smartInbox, smartPurge, smartRestore, smartRunHousekeeper, smartTrash } from './api-smart'
import { useAuthStore } from '@/store'
import { emitItemsChanged } from '@/utils/panelSync'
import type { Inbox, InboxEntry, TrashEntry } from './api-smart'

const message = useMessage()
const dialog = useDialog()
const authStore = useAuthStore()
// 彻底删除只给管理员（服务端同样校验）
const isAdmin = computed(() => authStore.userInfo?.role === 1)
const show = ref(false)
const tab = ref<'inbox' | 'trash'>('inbox')
const loading = ref(false)
const busy = ref(false)
const data = ref<Inbox | null>(null)
const trashList = ref<TrashEntry[]>([])
const picked = ref(new Set<string>())
const descEdit = ref<Record<number, string>>({})

const SECTIONS: Array<{ kind: InboxEntry['kind'], title: string, action: string, hint: string }> = [
  { kind: 'dead', title: '打不开的站', action: '删除', hint: '连续两次检测都失败' },
  { kind: 'dup', title: '重复收藏', action: '删除多余的', hint: '保留最早那个' },
  { kind: 'desc', title: '描述建议', action: '采用', hint: '可以先改再采用' },
  { kind: 'stale', title: '很久没点过', action: '删除', hint: '90 天没打开过' },
]
const key = (e: { kind: string, itemId: number }) => `${e.kind}:${e.itemId}`
const sections = computed(() => SECTIONS.map(s => ({ ...s, list: (data.value?.entries ?? []).filter(e => e.kind === s.kind) })).filter(s => s.list.length))
const total = computed(() => data.value?.entries.length ?? 0)

async function load() {
  loading.value = true
  try {
    if (tab.value === 'inbox') {
      const r: any = await smartInbox()
      if (r.code === 0) {
        data.value = r.data
        // 默认勾上：死链、重复、描述；“很久没点”默认不勾
        picked.value = new Set(r.data.entries.filter((e: InboxEntry) => e.kind !== 'stale').map(key))
        descEdit.value = Object.fromEntries(r.data.entries.filter((e: InboxEntry) => e.kind === 'desc').map((e: InboxEntry) => [e.itemId, e.detail?.description ?? '']))
      }
    }
    else {
      const r: any = await smartTrash()
      trashList.value = r.code === 0 ? r.data : []
    }
  }
  finally {
    loading.value = false
  }
}

function toggle(e: InboxEntry, on: boolean) {
  const s = new Set(picked.value)
  on ? s.add(key(e)) : s.delete(key(e))
  picked.value = s
}
function toggleSection(list: InboxEntry[], on: boolean) {
  const s = new Set(picked.value)
  list.forEach(e => on ? s.add(key(e)) : s.delete(key(e)))
  picked.value = s
}
const pickedEntries = computed(() => (data.value?.entries ?? []).filter(e => picked.value.has(key(e))))

async function apply() {
  const list = pickedEntries.value
  if (!list.length || busy.value)
    return
  busy.value = true
  try {
    const r: any = await smartApply(list.map(e => ({ kind: e.kind, itemId: e.itemId, ...(e.kind === 'desc' ? { description: descEdit.value[e.itemId] } : {}) })))
    if (r.code !== 0)
      throw new Error(r.msg)
    const okN = r.data.filter((x: any) => x.ok).length
    const delN = r.data.filter((x: any) => x.ok && x.kind !== 'desc').length
    message.success(`处理了 ${okN} 项${delN ? `，删掉的 ${delN} 个在回收站里` : ''}`)
    invalidateIndex()
    emitItemsChanged({ source: 'inbox' })
    await load()
  }
  catch (e: any) {
    message.error(e?.message || '处理失败')
  }
  finally {
    busy.value = false
  }
}

async function dismiss() {
  const list = pickedEntries.value
  if (!list.length)
    return
  await smartDismiss(list.map(e => ({ kind: e.kind, itemId: e.itemId })))
  message.info(`忽略了 ${list.length} 项，以后不再提`)
  await load()
}

async function runNow() {
  busy.value = true
  try {
    const r: any = await smartRunHousekeeper()
    if (r.code !== 0)
      return message.warning(r.msg || '稍后再试')
    message.success(`检测了 ${r.data.checked} 个链接`)
    await load()
  }
  finally {
    busy.value = false
  }
}

const purging = ref<Set<number>>(new Set())
/** 彻底删除：二次确认后物理删除，不可恢复（仅管理员） */
function purgeOne(t: TrashEntry) {
  if (!isAdmin.value || purging.value.has(t.itemId))
    return
  dialog.warning({
    title: '彻底删除',
    content: `「${t.title}」会被永久删除，不能再恢复。确定吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      purging.value.add(t.itemId)
      try {
        const r: any = await smartPurge([t.itemId])
        if (r.code !== 0) {
          message.warning(r.msg || '删除失败')
          return
        }
        if (!r.data?.purged)
          message.warning(`「${t.title}」没有删除（可能已经恢复或删除过）`)
        else
          message.success(`已彻底删除「${t.title}」`)
        trashList.value = trashList.value.filter(x => x.itemId !== t.itemId)
        invalidateIndex()
        await load()
      }
      finally {
        purging.value.delete(t.itemId)
      }
    },
  })
}

const restoring = ref<Set<number>>(new Set())
async function restoreOne(t: TrashEntry) {
  if (restoring.value.has(t.itemId))
    return
  restoring.value.add(t.itemId)
  try {
    const r: any = await smartRestore([t.itemId])
    if (r.code !== 0) {
      message.warning(r.msg || '恢复失败，稍后再试')
      return
    }
    if (!r.data?.restored) {
      message.warning(`「${t.title}」没有恢复（可能已经恢复过）`)
      await load()
      return
    }
    message.success(`已恢复「${t.title}」`)
    // 先从列表里拿掉，再把站直接放回首页原分组（不等整表刷新，QA r5）
    trashList.value = trashList.value.filter(x => x.itemId !== t.itemId)
    invalidateIndex()
    const ops = (r.data?.items || []).map((it: any) => {
      let icon: any
      try {
        icon = it.iconJson ? JSON.parse(it.iconJson) : undefined
      }
      catch {}
      return { op: 'restore', itemId: it.id, groupId: it.itemIconGroupId, item: { id: it.id, title: it.title, url: it.url, description: it.description, itemIconGroupId: it.itemIconGroupId, icon } }
    })
    emitItemsChanged({ source: 'trash', ops })
    load()
  }
  finally {
    restoring.value.delete(t.itemId)
  }
}

function ago(ts: number | null) {
  if (!ts)
    return '还没跑过'
  const m = Math.round((Date.now() - ts) / 60000)
  return m < 1 ? '刚刚' : m < 60 ? `${m} 分钟前` : m < 1440 ? `${Math.round(m / 60)} 小时前` : `${Math.round(m / 1440)} 天前`
}
function dateOf(ts: number) {
  const d = new Date(ts)
  const p2 = (n: number) => String(n).padStart(2, '0')
  // 带上时分：同名的站删过两次（不同 id）时能分清是哪一条（QA r4）
  return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())} ${p2(d.getHours())}:${p2(d.getMinutes())}`
}

const onOpen = (e: Event) => {
  tab.value = (e as CustomEvent).detail?.tab === 'trash' ? 'trash' : 'inbox'
  show.value = true
  load()
}
onMounted(() => window.addEventListener('xpanel:tidy-open', onOpen))
onBeforeUnmount(() => window.removeEventListener('xpanel:tidy-open', onOpen))
</script>

<template>
  <NModal v-model:show="show" preset="card" :title="tab === 'inbox' ? `待整理${total ? `（${total}）` : ''}` : '回收站'" style="width: min(640px, calc(100vw - 24px))" :bordered="false">
    <NTabs v-model:value="tab" type="segment" size="small" @update:value="load">
      <NTabPane name="inbox" tab="待整理">
        <div class="ti-progress">
          近 7 天检测过 {{ data?.progress.linksChecked ?? 0 }} / {{ data?.progress.linksTotal ?? 0 }} 个链接 · 上次 {{ ago(data?.progress.lastRunAt ?? null) }}
          <NButton text size="tiny" type="primary" :loading="busy" @click="runNow">
            现在跑一批
          </NButton>
        </div>
        <div v-if="loading" class="ti-empty">
          加载中…
        </div>
        <div v-else-if="!total" class="ti-empty">
          面板很干净，没有要处理的。
        </div>
        <div v-for="s in sections" v-else :key="s.kind" class="ti-sec">
          <div class="ti-sec-head">
            <NCheckbox
              :checked="s.list.every(e => picked.has(key(e)))"
              :indeterminate="s.list.some(e => picked.has(key(e))) && !s.list.every(e => picked.has(key(e)))"
              @update:checked="(v: boolean) => toggleSection(s.list, v)"
            />
            <b>{{ s.title }}</b><span class="ti-muted">{{ s.list.length }} 个 · {{ s.hint }}，勾选后{{ s.action }}</span>
          </div>
          <div v-for="e in s.list" :key="key(e)" class="ti-row">
            <NCheckbox :checked="picked.has(key(e))" @update:checked="(v: boolean) => toggle(e, v)" />
            <div class="ti-main">
              <a :href="e.url" target="_blank" rel="noopener noreferrer" class="ti-title">{{ e.title }}</a>
              <span class="ti-muted">{{ e.groupName }}</span>
              <div v-if="e.kind === 'dup'" class="ti-muted">
                与「{{ e.detail?.keepGroup }}」里的《{{ e.detail?.keepTitle }}》重复
              </div>
              <div v-else-if="e.kind === 'dead'" class="ti-muted">
                {{ e.detail?.status ? `HTTP ${e.detail.status}` : (e.detail?.error || '连不上') }}
              </div>
              <NInput v-else-if="e.kind === 'desc'" v-model:value="descEdit[e.itemId]" size="small" maxlength="80" class="ti-desc" />
            </div>
          </div>
        </div>
        <div v-if="total" class="ti-btns">
          <NButton type="primary" :loading="busy" :disabled="!pickedEntries.length" @click="apply">
            处理选中的 {{ pickedEntries.length }} 项
          </NButton>
          <NButton :disabled="!pickedEntries.length || busy" @click="dismiss">
            忽略选中
          </NButton>
        </div>
      </NTabPane>
      <NTabPane name="trash" tab="回收站">
        <div v-if="loading" class="ti-empty">
          加载中…
        </div>
        <div v-else-if="!trashList.length" class="ti-empty">
          回收站是空的。
        </div>
        <div v-for="t in trashList" v-else :key="t.itemId" class="ti-row">
          <div class="ti-main">
            <span class="ti-title">{{ t.title }}</span>
            <span class="ti-muted">{{ t.reason }} · {{ dateOf(t.deletedAt) }}<template v-if="t.url"> · {{ t.url }}</template></span>
          </div>
          <NButton size="small" :loading="restoring.has(t.itemId)" @click="restoreOne(t)">
            恢复
          </NButton>
          <NButton v-if="isAdmin" size="small" type="error" ghost :loading="purging.has(t.itemId)" @click="purgeOne(t)">
            彻底删除
          </NButton>
        </div>
      </NTabPane>
    </NTabs>
  </NModal>
</template>

<style scoped>
.ti-progress { font-size: 12px; opacity: .7; margin: 8px 0 4px; display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.ti-empty { padding: 28px 0; text-align: center; opacity: .6; }
.ti-sec { margin-top: 12px; }
.ti-sec-head { display: flex; align-items: center; gap: 8px; padding: 6px 0; border-bottom: 1px solid rgba(128, 128, 128, .15); }
.ti-row { display: flex; align-items: flex-start; gap: 10px; padding: 8px 2px; }
.ti-main { flex: 1; min-width: 0; }
.ti-title { font-size: 14px; margin-right: 8px; color: inherit; text-decoration: none; }
a.ti-title:hover { text-decoration: underline; }
.ti-muted { font-size: 12px; opacity: .55; }
.ti-desc { margin-top: 4px; }
.ti-btns { display: flex; gap: 10px; margin-top: 16px; }
</style>
