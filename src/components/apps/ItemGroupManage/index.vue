<script setup lang="ts">
import type { ComponentPublicInstance } from 'vue'
import { nextTick, onMounted, ref } from 'vue'
import { NButton, NSwitch, useDialog, useMessage } from 'naive-ui'
import { VueDraggable } from 'vue-draggable-plus'
import { deletes, edit, getList, saveSort } from '@/api/panel/itemIconGroup'
import { SvgIcon } from '@/components/common'
import { usePanelState } from '@/store'
import { isImeComposing } from '@/utils/cmn'
import { isApiErrorNotified } from '@/utils/request/apiMessage'
import { t } from '@/locales'

interface DraftGroup {
  title: string
  icon: string
  sort: number
  groupType: 'website' | 'webpage'
  isPrivate: boolean
}

const ms = useMessage()
const dialog = useDialog()
const panelState = usePanelState()

const groups = ref<Panel.ItemIconGroup[]>([])
const currentGroupType = ref<'website' | 'webpage'>('website')

// 行内新建草稿行（默认公开：isPrivate = false）
const draftGroup = ref<DraftGroup | null>(null)
const draftError = ref('')
const savingDraft = ref(false)
const draftRowRef = ref<HTMLElement | null>(null)
const draftInputRef = ref<HTMLInputElement | null>(null)

// 已有分组行内编辑态
const editingId = ref<number | null>(null)
const editingTitle = ref('')
const editingIsPrivate = ref(false)
const editingError = ref('')
const savingEdit = ref(false)
const editInputRef = ref<HTMLInputElement | null>(null)

// 浏览态直接切换开关的加载中行 ID 集合
const togglingIds = ref<Record<number, boolean>>({})

let sortSeq = 0
let listSeq = 0

function createDefaultDraft(groupType: 'website' | 'webpage'): DraftGroup {
  return {
    title: '',
    icon: 'lucide:folder',
    sort: 9999,
    groupType,
    isPrivate: false,
  }
}

function setEditInputRef(el: Element | ComponentPublicInstance | null) {
  editInputRef.value = el instanceof HTMLInputElement ? el : null
}

function isRowToggling(id?: number): boolean {
  return typeof id === 'number' && Boolean(togglingIds.value[id])
}

function focusDraftInput(scrollIntoView = false) {
  nextTick(() => {
    if (scrollIntoView)
      draftRowRef.value?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
    draftInputRef.value?.focus()
  })
}

function focusEditInput() {
  nextTick(() => {
    const input = editInputRef.value
    if (!input)
      return
    input.focus()
    const len = input.value.length
    input.setSelectionRange?.(len, len)
  })
}

function cancelInlineEdit() {
  editingId.value = null
  editingTitle.value = ''
  editingIsPrivate.value = false
  editingError.value = ''
}

function cancelDraft() {
  draftGroup.value = null
  draftError.value = ''
}

function handleAddGroup() {
  if (savingDraft.value)
    return
  cancelInlineEdit()
  if (!draftGroup.value) {
    draftGroup.value = createDefaultDraft(currentGroupType.value)
    draftError.value = ''
  }
  focusDraftInput(true)
}

function handleEditGroup(groupInfo: Panel.ItemIconGroup) {
  if (typeof groupInfo.id !== 'number' || savingEdit.value || isRowToggling(groupInfo.id))
    return
  if (draftGroup.value && !draftGroup.value.title.trim())
    cancelDraft()
  editingId.value = groupInfo.id
  editingTitle.value = groupInfo.title || ''
  editingIsPrivate.value = Boolean(groupInfo.isPrivate)
  editingError.value = ''
  focusEditInput()
}

function handleSwitchGroupType(groupType: 'website' | 'webpage') {
  if (currentGroupType.value === groupType)
    return
  cancelInlineEdit()
  cancelDraft()
  currentGroupType.value = groupType
  refreshList()
}

function handleDraftPublicChange(isPublic: boolean) {
  if (!draftGroup.value || savingDraft.value)
    return
  draftGroup.value.isPrivate = !isPublic
}

function handleEditingPublicChange(isPublic: boolean) {
  if (savingEdit.value)
    return
  editingIsPrivate.value = !isPublic
}

function handleRowPublicChange(groupInfo: Panel.ItemIconGroup, isPublic: boolean) {
  const id = groupInfo.id
  if (typeof id !== 'number')
    return

  if (editingId.value === id) {
    handleEditingPublicChange(isPublic)
    return
  }

  const nextPrivate = !isPublic
  const prevPrivate = Boolean(groupInfo.isPrivate)
  if (nextPrivate === prevPrivate || isRowToggling(id))
    return

  togglingIds.value = { ...togglingIds.value, [id]: true }
  groupInfo.isPrivate = nextPrivate

  edit({
    ...groupInfo,
    title: (groupInfo.title || '').trim(),
    groupType: groupInfo.groupType || currentGroupType.value,
    isPrivate: nextPrivate,
  }).then((res) => {
    if (res.code !== 0) {
      groupInfo.isPrivate = prevPrivate
      if (!isApiErrorNotified(res))
        ms.error(res.msg || t('common.saveFail'))
      return
    }
    ms.success(t('common.saveSuccess'))
    panelState.bumpGroupsVersion()
  }).catch(() => {
    groupInfo.isPrivate = prevPrivate
    ms.error(t('common.networkError'))
  }).finally(() => {
    const nextMap = { ...togglingIds.value }
    delete nextMap[id]
    togglingIds.value = nextMap
  })
}

function handleSaveDraft() {
  if (!draftGroup.value || savingDraft.value)
    return
  const title = (draftGroup.value.title || '').trim()
  if (!title) {
    draftError.value = t('apps.itemGroupManage.groupNameRequired')
    ms.warning(draftError.value)
    focusDraftInput(false)
    return
  }

  draftError.value = ''
  savingDraft.value = true
  const payload = {
    ...draftGroup.value,
    title,
    groupType: draftGroup.value.groupType || currentGroupType.value,
    isPrivate: Boolean(draftGroup.value.isPrivate),
  }

  edit<Panel.ItemIconGroup>(payload).then((res) => {
    if (res.code !== 0) {
      draftError.value = res.msg || t('common.saveFail')
      if (!isApiErrorNotified(res))
        ms.error(draftError.value)
      focusDraftInput(false)
      return
    }
    ms.success(t('common.saveSuccess'))
    cancelDraft()
    refreshList()
    panelState.bumpGroupsVersion()
  }).catch(() => {
    ms.error(t('common.networkError'))
  }).finally(() => {
    savingDraft.value = false
  })
}

function handleSaveEdit(groupInfo: Panel.ItemIconGroup) {
  if (typeof groupInfo.id !== 'number' || editingId.value !== groupInfo.id || savingEdit.value)
    return
  const title = (editingTitle.value || '').trim()
  if (!title) {
    editingError.value = t('apps.itemGroupManage.groupNameRequired')
    ms.warning(editingError.value)
    focusEditInput()
    return
  }

  editingError.value = ''
  savingEdit.value = true
  const nextPrivate = Boolean(editingIsPrivate.value)

  edit<Panel.ItemIconGroup>({
    ...groupInfo,
    title,
    groupType: groupInfo.groupType || currentGroupType.value,
    isPrivate: nextPrivate,
  }).then((res) => {
    if (res.code !== 0) {
      editingError.value = res.msg || t('common.saveFail')
      if (!isApiErrorNotified(res))
        ms.error(editingError.value)
      focusEditInput()
      return
    }
    groupInfo.title = title
    groupInfo.isPrivate = nextPrivate
    ms.success(t('common.saveSuccess'))
    cancelInlineEdit()
    refreshList()
    panelState.bumpGroupsVersion()
  }).catch(() => {
    ms.error(t('common.networkError'))
  }).finally(() => {
    savingEdit.value = false
  })
}

function handleDraftKeydown(e: KeyboardEvent) {
  if (isImeComposing(e))
    return
  if (e.key === 'Enter') {
    e.preventDefault()
    handleSaveDraft()
  }
  else if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    cancelDraft()
  }
}

function handleEditKeydown(groupInfo: Panel.ItemIconGroup, e: KeyboardEvent) {
  if (isImeComposing(e))
    return
  if (e.key === 'Enter') {
    e.preventDefault()
    handleSaveEdit(groupInfo)
  }
  else if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    cancelInlineEdit()
  }
}

function handleDragSortUpdate() {
  const reqSeq = ++sortSeq
  const reqType = currentGroupType.value
  nextTick(() => {
    if (reqSeq !== sortSeq || reqType !== currentGroupType.value)
      return
    const saveItems: Common.SortItemRequest[] = groups.value
      .filter(el => typeof el.id === 'number')
      .map((el, i) => ({
        id: el.id as number,
        sort: i + 1,
      }))
    if (saveItems.length === 0)
      return
    saveSort(saveItems).then(({ code, msg }) => {
      if (reqSeq !== sortSeq)
        return
      if (code === 0) {
        ms.success(t('common.saveSuccess'))
        panelState.bumpGroupsVersion()
      }
      else {
        ms.error(`${t('common.saveFail')}: ${msg || ''}`)
        refreshList()
      }
    }).catch(() => {
      if (reqSeq !== sortSeq)
        return
      ms.error(t('common.networkError'))
      refreshList()
    })
  })
}

function handleDelete(groupInfo: Panel.ItemIconGroup) {
  dialog.warning({
    title: t('common.warning'),
    content: t('apps.itemGroupManage.deleteWarnText', { name: groupInfo.title }),
    positiveText: t('common.confirm'),
    negativeText: t('common.cancel'),
    transformOrigin: 'center',
    onPositiveClick: () => {
      if (!groupInfo.id)
        return
      deletes([groupInfo.id]).then(({ code, msg }) => {
        if (code !== 0) {
          ms.error(`${t('common.deleteFail')}: ${msg || ''}`)
        }
        else {
          if (editingId.value === groupInfo.id)
            cancelInlineEdit()
          ms.success(t('common.deleteSuccess'))
          refreshList()
          panelState.bumpGroupsVersion()
        }
      })
    },
  })
}

function refreshList() {
  const seq = ++listSeq
  const reqType = currentGroupType.value
  getList<Common.ListResponse<Panel.ItemIconGroup[]>>(reqType).then(({ code, data }) => {
    if (seq !== listSeq || reqType !== currentGroupType.value)
      return
    if (code === 0)
      groups.value = data.list || []
  })
}

onMounted(() => {
  refreshList()
})
</script>

<template>
  <div class="sp-group-manage">
    <div class="sp-gm-toolbar">
      <div class="sp-segment-group" role="group" :aria-label="$t('apps.itemGroupManage.appName')">
        <button
          type="button"
          class="sp-segment-btn"
          :class="{ 'is-active': currentGroupType === 'website' }"
          :aria-pressed="currentGroupType === 'website'"
          @click="handleSwitchGroupType('website')"
        >
          {{ $t('common.websiteNav') }}
        </button>
        <button
          type="button"
          class="sp-segment-btn"
          :class="{ 'is-active': currentGroupType === 'webpage' }"
          :aria-pressed="currentGroupType === 'webpage'"
          @click="handleSwitchGroupType('webpage')"
        >
          {{ $t('common.webpageFav') }}
        </button>
      </div>

      <div class="flex items-center gap-2">
        <NButton type="primary" size="small" @click="handleAddGroup">
          <template #icon>
            <SvgIcon icon="lucide:plus" />
          </template>
          {{ $t('common.add') }}
        </NButton>
      </div>
    </div>

    <div class="sp-gm-list-wrap">
      <VueDraggable
        v-model="groups"
        item-key="id"
        handle=".sp-gm-drag-handle"
        ghost-class="sp-gm-row-ghost"
        chosen-class="sp-gm-row-chosen"
        :animation="220"
        class="sp-gm-list"
        @update="handleDragSortUpdate"
      >
        <div
          v-for="item in groups"
          :key="item.id"
          class="sp-gm-row"
          :class="{ 'is-editing': editingId === item.id }"
        >
          <div class="sp-gm-main">
            <span
              v-if="editingId !== item.id"
              class="sp-gm-drag-handle"
              role="button"
              tabindex="-1"
              :aria-label="$t('common.sort')"
            >
              <svg
                viewBox="0 0 16 16"
                width="15"
                height="15"
                fill="currentColor"
                aria-hidden="true"
              >
                <circle cx="5.5" cy="3.5" r="1.2" />
                <circle cx="10.5" cy="3.5" r="1.2" />
                <circle cx="5.5" cy="8" r="1.2" />
                <circle cx="10.5" cy="8" r="1.2" />
                <circle cx="5.5" cy="12.5" r="1.2" />
                <circle cx="10.5" cy="12.5" r="1.2" />
              </svg>
            </span>
            <span v-else class="sp-gm-drag-placeholder" aria-hidden="true">
              <svg
                viewBox="0 0 16 16"
                width="15"
                height="15"
                fill="currentColor"
              >
                <circle cx="5.5" cy="3.5" r="1.2" />
                <circle cx="10.5" cy="3.5" r="1.2" />
                <circle cx="5.5" cy="8" r="1.2" />
                <circle cx="10.5" cy="8" r="1.2" />
                <circle cx="5.5" cy="12.5" r="1.2" />
                <circle cx="10.5" cy="12.5" r="1.2" />
              </svg>
            </span>

            <SvgIcon
              icon="lucide:folder"
              class="text-[16px] shrink-0"
              style="color: var(--sp-ink-muted);"
            />

            <input
              v-if="editingId === item.id"
              :ref="setEditInputRef"
              v-model="editingTitle"
              type="text"
              class="sp-gm-inline-input"
              :class="{ 'is-error': Boolean(editingError) }"
              maxlength="20"
              enterkeyhint="done"
              :placeholder="$t('apps.itemGroupManage.groupNameRequired')"
              :aria-label="$t('apps.itemGroupManage.groupName')"
              :aria-invalid="editingError ? 'true' : undefined"
              :disabled="savingEdit"
              @input="editingError = ''"
              @keydown="handleEditKeydown(item, $event)"
            >
            <span
              v-else
              class="sp-gm-title-text truncate text-[13.5px] font-medium"
              style="color: var(--sp-ink);"
              :title="item.title"
            >
              {{ item.title }}
            </span>
          </div>

          <div
            class="sp-gm-visibility-switch"
            :title="(editingId === item.id ? editingIsPrivate : Boolean(item.isPrivate)) ? $t('apps.itemGroupManage.visibilityPrivateHint') : $t('apps.itemGroupManage.visibilitySharedHint')"
          >
            <button
              type="button"
              class="sp-gm-vis-label"
              :class="{ 'is-active': editingId === item.id ? editingIsPrivate : Boolean(item.isPrivate) }"
              :disabled="savingEdit || isRowToggling(item.id)"
              @click="handleRowPublicChange(item, false)"
            >
              {{ $t('apps.itemGroupManage.visibilityPrivate') }}
            </button>
            <NSwitch
              size="small"
              :value="!(editingId === item.id ? editingIsPrivate : Boolean(item.isPrivate))"
              :loading="isRowToggling(item.id)"
              :disabled="savingEdit"
              :aria-label="`${$t('apps.itemGroupManage.visibility')}: ${(editingId === item.id ? editingIsPrivate : Boolean(item.isPrivate)) ? $t('apps.itemGroupManage.visibilityPrivate') : $t('apps.itemGroupManage.visibilityShared')}`"
              @update:value="(val: boolean) => handleRowPublicChange(item, val)"
            />
            <button
              type="button"
              class="sp-gm-vis-label"
              :class="{ 'is-active is-public': !(editingId === item.id ? editingIsPrivate : Boolean(item.isPrivate)) }"
              :disabled="savingEdit || isRowToggling(item.id)"
              @click="handleRowPublicChange(item, true)"
            >
              {{ $t('apps.itemGroupManage.visibilityShared') }}
            </button>
          </div>

          <div class="sp-gm-actions">
            <template v-if="editingId === item.id">
              <NButton
                size="tiny"
                type="primary"
                :loading="savingEdit"
                :aria-label="$t('common.save')"
                :title="$t('common.save')"
                @click="handleSaveEdit(item)"
              >
                <template #icon>
                  <SvgIcon icon="lucide:save" />
                </template>
              </NButton>
              <NButton
                size="tiny"
                secondary
                :disabled="savingEdit"
                :aria-label="$t('common.cancel')"
                :title="$t('common.cancel')"
                @click="cancelInlineEdit"
              >
                <template #icon>
                  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true">
                    <path d="M4 4l8 8M12 4l-8 8" />
                  </svg>
                </template>
              </NButton>
            </template>
            <template v-else>
              <NButton
                size="tiny"
                secondary
                :disabled="isRowToggling(item.id)"
                :aria-label="$t('common.edit')"
                :title="$t('common.edit')"
                @click="handleEditGroup(item)"
              >
                <template #icon>
                  <SvgIcon icon="lucide:square-pen" />
                </template>
              </NButton>
              <NButton
                size="tiny"
                secondary
                type="error"
                :disabled="isRowToggling(item.id)"
                :aria-label="$t('common.delete')"
                :title="$t('common.delete')"
                @click="handleDelete(item)"
              >
                <template #icon>
                  <SvgIcon icon="lucide:trash-2" />
                </template>
              </NButton>
            </template>
          </div>
        </div>
      </VueDraggable>

      <!-- 行内新增分组行 -->
      <div
        v-if="draftGroup"
        ref="draftRowRef"
        class="sp-gm-row is-editing is-draft"
      >
        <div class="sp-gm-main">
          <span class="sp-gm-drag-placeholder" aria-hidden="true">
            <svg
              viewBox="0 0 16 16"
              width="15"
              height="15"
              fill="currentColor"
            >
              <circle cx="5.5" cy="3.5" r="1.2" />
              <circle cx="10.5" cy="3.5" r="1.2" />
              <circle cx="5.5" cy="8" r="1.2" />
              <circle cx="10.5" cy="8" r="1.2" />
              <circle cx="5.5" cy="12.5" r="1.2" />
              <circle cx="10.5" cy="12.5" r="1.2" />
            </svg>
          </span>

          <SvgIcon
            icon="lucide:folder"
            class="text-[16px] shrink-0"
            style="color: var(--sp-ink-muted);"
          />

          <input
            ref="draftInputRef"
            v-model="draftGroup.title"
            type="text"
            class="sp-gm-inline-input"
            :class="{ 'is-error': Boolean(draftError) }"
            maxlength="20"
            enterkeyhint="done"
            :placeholder="$t('apps.itemGroupManage.groupNameRequired')"
            :aria-label="$t('apps.itemGroupManage.groupName')"
            :aria-invalid="draftError ? 'true' : undefined"
            :disabled="savingDraft"
            @input="draftError = ''"
            @keydown="handleDraftKeydown"
          >
        </div>

        <div
          class="sp-gm-visibility-switch"
          :title="draftGroup.isPrivate ? $t('apps.itemGroupManage.visibilityPrivateHint') : $t('apps.itemGroupManage.visibilitySharedHint')"
        >
          <button
            type="button"
            class="sp-gm-vis-label"
            :class="{ 'is-active': draftGroup.isPrivate }"
            :disabled="savingDraft"
            @click="handleDraftPublicChange(false)"
          >
            {{ $t('apps.itemGroupManage.visibilityPrivate') }}
          </button>
          <NSwitch
            size="small"
            :value="!draftGroup.isPrivate"
            :disabled="savingDraft"
            :aria-label="`${$t('apps.itemGroupManage.visibility')}: ${draftGroup.isPrivate ? $t('apps.itemGroupManage.visibilityPrivate') : $t('apps.itemGroupManage.visibilityShared')}`"
            @update:value="handleDraftPublicChange"
          />
          <button
            type="button"
            class="sp-gm-vis-label"
            :class="{ 'is-active is-public': !draftGroup.isPrivate }"
            :disabled="savingDraft"
            @click="handleDraftPublicChange(true)"
          >
            {{ $t('apps.itemGroupManage.visibilityShared') }}
          </button>
        </div>

        <div class="sp-gm-actions">
          <NButton
            size="tiny"
            type="primary"
            :loading="savingDraft"
            :aria-label="$t('common.save')"
            :title="$t('common.save')"
            @click="handleSaveDraft"
          >
            <template #icon>
              <SvgIcon icon="lucide:save" />
            </template>
          </NButton>
          <NButton
            size="tiny"
            secondary
            :disabled="savingDraft"
            :aria-label="$t('common.cancel')"
            :title="$t('common.cancel')"
            @click="cancelDraft"
          >
            <template #icon>
              <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true">
                <path d="M4 4l8 8M12 4l-8 8" />
              </svg>
            </template>
          </NButton>
        </div>
      </div>

      <div v-if="groups.length === 0 && !draftGroup" class="py-10 text-center text-sm" style="color: var(--sp-ink-muted);">
        {{ $t('common.noData') }}
      </div>
    </div>
  </div>
</template>

<style scoped>
.sp-group-manage {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.sp-gm-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.sp-segment-group {
  display: inline-flex;
  padding: 5px;
  gap: 2px;
  border-radius: var(--sp-ui-radius);
  border: none;
  box-shadow: inset 0 0 0 1px var(--sp-border);
  background-color: var(--sp-subtle);
}

.sp-segment-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 32px;
  border: none;
  background: transparent;
  padding: 0 14px;
  border-radius: max(0px, calc(var(--sp-ui-radius) - 5px));
  font-size: 12.5px;
  font-weight: 500;
  color: var(--sp-ink-secondary);
  cursor: pointer;
  transition: background-color var(--sp-dur-fast) var(--sp-ease), color var(--sp-dur-fast) var(--sp-ease);
}

.sp-segment-btn.is-active {
  background-color: var(--sp-surface);
  color: var(--sp-accent);
}

.sp-gm-list-wrap {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 0;
}

.sp-gm-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.sp-gm-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  padding: 10px 14px 10px 10px;
  border-radius: var(--sp-ui-radius-sm);
  border: 1px solid var(--sp-border);
  background-color: var(--sp-surface);
  transition: border-color var(--sp-dur-fast) var(--sp-ease),
              background-color var(--sp-dur-fast) var(--sp-ease);
}

.sp-gm-row:hover {
  border-color: var(--sp-hover-border);
}

.sp-gm-main {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 1;
  min-width: 0;
}

.sp-gm-title-text {
  min-width: 0;
  line-height: 28px;
}

.sp-gm-inline-input {
  flex: 1;
  min-width: 0;
  width: 100%;
  height: 28px;
  padding: 0;
  margin: 0;
  border: none;
  outline: none;
  box-shadow: none;
  background: transparent;
  font-family: inherit;
  font-size: 13.5px;
  font-weight: 500;
  line-height: 28px;
  color: var(--sp-ink);
  caret-color: var(--sp-accent);
  appearance: none;
}

.sp-gm-inline-input::placeholder {
  color: var(--sp-ink-muted);
  font-weight: 400;
}

.sp-gm-inline-input:focus,
.sp-gm-inline-input:focus-visible {
  outline: none;
  border: none;
  box-shadow: none;
}

.sp-gm-inline-input.is-error::placeholder {
  color: var(--sp-field-warn);
}

.sp-gm-inline-input:disabled {
  opacity: 0.65;
  cursor: wait;
}

.sp-gm-drag-handle,
.sp-gm-drag-placeholder {
  width: 24px;
  height: 28px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--sp-ink-muted);
  border-radius: var(--sp-ui-radius-xs);
  user-select: none;
}

.sp-gm-drag-handle {
  cursor: grab;
  touch-action: none;
  transition: color var(--sp-dur-fast) var(--sp-ease),
              background-color var(--sp-dur-fast) var(--sp-ease);
}

.sp-gm-drag-handle:hover {
  color: var(--sp-ink);
  background-color: var(--sp-subtle);
}

.sp-gm-drag-handle:active {
  cursor: grabbing;
  color: var(--sp-accent);
}

.sp-gm-drag-placeholder {
  opacity: 0.45;
  cursor: default;
}

.sp-gm-row-chosen {
  border-color: var(--sp-accent);
}

.sp-gm-row-ghost {
  opacity: 0.45;
  border-style: dashed;
  border-color: var(--sp-accent);
  background-color: var(--sp-accent-tint);
}

.sp-gm-visibility-switch {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  flex-shrink: 0;
}

.sp-gm-vis-label {
  border: none;
  background: transparent;
  padding: 0;
  font-size: 12px;
  font-weight: 400;
  line-height: 1;
  color: var(--sp-ink-muted);
  cursor: pointer;
  white-space: nowrap;
  user-select: none;
  transition: color var(--sp-dur-fast) var(--sp-ease);
}

.sp-gm-vis-label:hover:not(:disabled) {
  color: var(--sp-ink);
}

.sp-gm-vis-label.is-active {
  color: var(--sp-ink);
  font-weight: 500;
}

.sp-gm-vis-label.is-active.is-public {
  color: var(--sp-accent);
}

.sp-gm-vis-label:disabled {
  cursor: not-allowed;
  opacity: 0.55;
}

.sp-gm-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

@media (max-width: 640px) {
  .sp-gm-row {
    flex-wrap: wrap;
    gap: 10px 12px;
    padding: 10px 12px 10px 8px;
  }

  .sp-gm-main {
    flex: 1 1 100%;
  }

  .sp-gm-visibility-switch {
    margin-left: 34px;
  }

  .sp-gm-actions {
    margin-left: auto;
  }
}
</style>
