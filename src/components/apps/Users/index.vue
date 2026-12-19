<script lang="ts" setup>
import { computed, h, onMounted, reactive, ref, watch } from 'vue'
import { NButton, NDataTable, NInput, NSwitch, NTag, NTooltip, useDialog, useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import EditUser from './EditUser/index.vue'
import { getMultiAccountSwitch, getPublicVisitUser, getSlogan, setMultiAccountSwitch, setPublicVisitUser, setSlogan, deletes as usersDeletes, getList as usersGetList } from '@/api/panel/users'
import { AppPagination, SvgIcon } from '@/components/common'
import { useAppStore, useAuthStore } from '@/store'
import { EXTENSION_SLOGAN_MAX_LENGTH, PANEL_SLOGAN_MAX_LENGTH, sanitizeSloganText } from '@/utils/slogan'
import { clearCrossAccountLocalCache, isImeComposing, syncSavedAccountPoolSessions } from '@/utils/cmn'
import { useUserStore } from '@/store'
import { router } from '@/router'
import { isApiErrorNotified } from '@/utils/request/apiMessage'
import { t } from '@/locales'
import { AdminAuthRole } from '@/enums/admin'

const message = useMessage()
const appStore = useAppStore()
const authStore = useAuthStore()
const userStore = useUserStore()
const tableIsLoading = ref<boolean>(false)
const editUserDialogShow = ref<boolean>(false)
const keyword = ref<string>('')
const editUserUserInfo = ref<User.Info>()
const dialog = useDialog()
const publicVisitUserId = ref<number | null>(null)
const togglingPublicUserId = ref<number | null>(null)
const multiAccountSwitch = ref<boolean>(authStore.multiAccountSwitch)
const togglingMultiAccount = ref<boolean>(false)
let publicVisitMutationVer = 0
let multiAccountSwitchMutationVer = 0
let sloganMutationVer = 0

const panelDefaultSlogan = computed(() => t('adminSettingUsers.panelDefaultSlogan'))
const extensionDefaultSlogan = computed(() => t('adminSettingUsers.extensionDefaultSlogan'))
const panelSloganDraft = ref<string>(
  sanitizeSloganText(appStore.panelSlogan, PANEL_SLOGAN_MAX_LENGTH) || panelDefaultSlogan.value,
)
const extensionSloganDraft = ref<string>(
  sanitizeSloganText(appStore.extensionSlogan, EXTENSION_SLOGAN_MAX_LENGTH) || extensionDefaultSlogan.value,
)
const activeSloganField = ref<'panel' | 'extension' | null>(null)
const savingSlogan = ref<boolean>(false)

function resolveStoredSlogan(raw: string, defaultText: string, maxLength: number): string {
  const cleaned = sanitizeSloganText(raw, maxLength)
  if (!cleaned || cleaned === defaultText)
    return ''
  return cleaned
}

const hasCustomSlogan = computed(() => {
  const panelStored = resolveStoredSlogan(panelSloganDraft.value, panelDefaultSlogan.value, PANEL_SLOGAN_MAX_LENGTH)
  const extStored = resolveStoredSlogan(extensionSloganDraft.value, extensionDefaultSlogan.value, EXTENSION_SLOGAN_MAX_LENGTH)
  return Boolean(
    panelStored
    || extStored
    || sanitizeSloganText(appStore.panelSlogan, PANEL_SLOGAN_MAX_LENGTH)
    || sanitizeSloganText(appStore.extensionSlogan, EXTENSION_SLOGAN_MAX_LENGTH),
  )
})

watch(
  [() => appStore.panelSlogan, panelDefaultSlogan],
  ([stored, def]) => {
    if (activeSloganField.value === 'panel')
      return
    const next = sanitizeSloganText(stored, PANEL_SLOGAN_MAX_LENGTH) || def
    if (panelSloganDraft.value !== next)
      panelSloganDraft.value = next
  },
)

watch(
  [() => appStore.extensionSlogan, extensionDefaultSlogan],
  ([stored, def]) => {
    if (activeSloganField.value === 'extension')
      return
    const next = sanitizeSloganText(stored, EXTENSION_SLOGAN_MAX_LENGTH) || def
    if (extensionSloganDraft.value !== next)
      extensionSloganDraft.value = next
  },
)

function handleSloganBlur(field: 'panel' | 'extension') {
  if (activeSloganField.value === field)
    activeSloganField.value = null
  if (field === 'panel') {
    const stored = resolveStoredSlogan(panelSloganDraft.value, panelDefaultSlogan.value, PANEL_SLOGAN_MAX_LENGTH)
    panelSloganDraft.value = stored || panelDefaultSlogan.value
  }
  else {
    const stored = resolveStoredSlogan(extensionSloganDraft.value, extensionDefaultSlogan.value, EXTENSION_SLOGAN_MAX_LENGTH)
    extensionSloganDraft.value = stored || extensionDefaultSlogan.value
  }
}

async function handleSaveSlogans() {
  if (savingSlogan.value)
    return
  const panelStored = resolveStoredSlogan(panelSloganDraft.value, panelDefaultSlogan.value, PANEL_SLOGAN_MAX_LENGTH)
  const extStored = resolveStoredSlogan(extensionSloganDraft.value, extensionDefaultSlogan.value, EXTENSION_SLOGAN_MAX_LENGTH)
  panelSloganDraft.value = panelStored || panelDefaultSlogan.value
  extensionSloganDraft.value = extStored || extensionDefaultSlogan.value
  sloganMutationVer += 1
  savingSlogan.value = true
  try {
    const res = await setSlogan({
      panelSlogan: panelStored,
      extensionSlogan: extStored,
    })
    if (res.code === 0) {
      const savedPanel = sanitizeSloganText(res.data?.panelSlogan ?? panelStored, PANEL_SLOGAN_MAX_LENGTH)
      const savedExt = sanitizeSloganText(res.data?.extensionSlogan ?? extStored, EXTENSION_SLOGAN_MAX_LENGTH)
      appStore.setSlogans({ panelSlogan: savedPanel, extensionSlogan: savedExt })
      panelSloganDraft.value = savedPanel || panelDefaultSlogan.value
      extensionSloganDraft.value = savedExt || extensionDefaultSlogan.value
      message.success(t('adminSettingUsers.sloganSaved'))
    }
    else if (!isApiErrorNotified(res)) {
      message.error(res.msg || t('adminSettingUsers.sloganSaveFailed'))
    }
  }
  catch {
    message.error(t('common.networkError'))
  }
  finally {
    savingSlogan.value = false
  }
}

async function handleResetDefaultSlogans() {
  if (savingSlogan.value || !hasCustomSlogan.value)
    return
  activeSloganField.value = null
  sloganMutationVer += 1
  savingSlogan.value = true
  try {
    const res = await setSlogan({
      panelSlogan: '',
      extensionSlogan: '',
    })
    if (res.code === 0) {
      appStore.setSlogans({ panelSlogan: '', extensionSlogan: '' })
      panelSloganDraft.value = panelDefaultSlogan.value
      extensionSloganDraft.value = extensionDefaultSlogan.value
      message.success(t('adminSettingUsers.sloganResetSuccess'))
    }
    else if (!isApiErrorNotified(res)) {
      message.error(res.msg || t('adminSettingUsers.sloganSaveFailed'))
    }
  }
  catch {
    message.error(t('common.networkError'))
  }
  finally {
    savingSlogan.value = false
  }
}

function handleSloganEnter(field: 'panel' | 'extension', e: KeyboardEvent) {
  if (isImeComposing(e))
    return
  e.preventDefault()
  handleSloganBlur(field)
  void handleSaveSlogans()
}

const totalAdminCount = ref<number | null>(null)
const totalUserCount = ref<number | null>(null)
const userList = ref<User.Info[]>([])

const isSingleAccountOnly = computed(() =>
  totalUserCount.value !== null && totalUserCount.value < 2,
)
const isMultiAccountSwitchDisabled = computed(() =>
  togglingMultiAccount.value || totalUserCount.value === null || isSingleAccountOnly.value,
)

watch(
  () => authStore.multiAccountSwitch,
  (val) => {
    if (!togglingMultiAccount.value)
      multiAccountSwitch.value = isSingleAccountOnly.value ? false : val
  },
)

function syncTotalUserCount(nextTotal: number) {
  totalUserCount.value = nextTotal
  if (nextTotal < 2 && (multiAccountSwitch.value || authStore.multiAccountSwitch)) {
    multiAccountSwitchMutationVer += 1
    multiAccountSwitch.value = false
    authStore.setMultiAccountSwitch(false)
  }
}

async function handleToggleMultiAccountSwitch(nextEnabled: boolean) {
  if (togglingMultiAccount.value || multiAccountSwitch.value === nextEnabled)
    return
  if (nextEnabled && (totalUserCount.value === null || totalUserCount.value < 2)) {
    message.warning(t('adminSettingUsers.multiAccountNeedTwoUsers'))
    return
  }
  multiAccountSwitchMutationVer += 1
  const prev = multiAccountSwitch.value
  multiAccountSwitch.value = nextEnabled
  togglingMultiAccount.value = true
  try {
    const res = await setMultiAccountSwitch(nextEnabled)
    if (res.code === 0) {
      if (typeof res.data?.totalUserCount === 'number')
        syncTotalUserCount(res.data.totalUserCount)
      authStore.setMultiAccountSwitch(nextEnabled)
      if (nextEnabled)
        void syncSavedAccountPoolSessions(true)
      message.success(t('common.success'))
    }
    else {
      multiAccountSwitch.value = prev
      if (!isApiErrorNotified(res))
        message.error(res.msg || t('common.failed'))
    }
  }
  catch {
    multiAccountSwitch.value = prev
    message.error(t('common.failed'))
  }
  finally {
    togglingMultiAccount.value = false
  }
}

function isLastAdmin(row: User.Info): boolean {
  if (row.role !== AdminAuthRole.admin)
    return false
  if (row.status !== undefined && row.status !== 1)
    return false
  return totalAdminCount.value !== null && totalAdminCount.value <= 1
}

async function handleTogglePublicVisit(row: User.Info, nextPublic: boolean) {
  const rowId = row.id as number | undefined
  if (!rowId || togglingPublicUserId.value !== null)
    return
  const isCurrentlyPublic = Boolean(publicVisitUserId.value && publicVisitUserId.value === rowId)
  if (isCurrentlyPublic === nextPublic)
    return

  publicVisitMutationVer += 1
  const prevPublicUserId = publicVisitUserId.value
  // 互斥切换：全站仅允许公开一个账号，打开新账号时另一个自动关闭
  publicVisitUserId.value = nextPublic ? rowId : null
  togglingPublicUserId.value = rowId
  try {
    const res = await setPublicVisitUser(nextPublic ? rowId : null)
    if (res.code === 0) {
      authStore.setPublicVisitEnabled(Boolean(nextPublic && (row.status === undefined || row.status === 1)))
      message.success(t('common.success'))
    }
    else {
      publicVisitUserId.value = prevPublicUserId
      if (!isApiErrorNotified(res))
        message.error(res.msg || t('common.failed'))
    }
  }
  catch {
    publicVisitUserId.value = prevPublicUserId
    message.error(t('common.failed'))
  }
  finally {
    togglingPublicUserId.value = null
  }
}

const createColumns = ({
  update,
}: {
  update: (row: User.Info) => void
}): DataTableColumns<User.Info> => {
  return [
    {
      title: t('common.username'),
      key: 'username',
      render(row: User.Info) {
        const badges = []
        if (row.username === authStore.userInfo?.username)
          badges.push(h(NTag, { size: 'tiny', type: 'info', bordered: false }, { default: () => t('adminSettingUsers.currentUseUsername') }))

        return h('div', { class: 'flex items-center gap-1.5 flex-wrap' }, [
          h('span', { class: 'font-medium' }, row.username || '-'),
          ...badges,
        ])
      },
    },
    {
      title: t('apps.itemGroupManage.visibility'),
      key: 'publicVisit',
      width: 136,
      render(row: User.Info) {
        const isPublic = Boolean(publicVisitUserId.value && publicVisitUserId.value === row.id)
        const isBusy = togglingPublicUserId.value !== null
        const isRowLoading = togglingPublicUserId.value === row.id

        return h('div', { class: 'sp-user-visibility-switch' }, [
          h(
            'button',
            {
              type: 'button',
              class: ['sp-user-vis-label', { 'is-active': !isPublic }],
              disabled: isBusy,
              onClick: () => handleTogglePublicVisit(row, false),
            },
            t('apps.itemGroupManage.visibilityPrivate'),
          ),
          h(NSwitch, {
            'size': 'small',
            'value': isPublic,
            'loading': isRowLoading,
            'disabled': isBusy && !isRowLoading,
            'aria-label': `${t('apps.itemGroupManage.visibility')}: ${isPublic ? t('apps.itemGroupManage.visibilityShared') : t('apps.itemGroupManage.visibilityPrivate')}`,
            'onUpdate:value': (val: boolean) => handleTogglePublicVisit(row, val),
          }),
          h(
            'button',
            {
              type: 'button',
              class: ['sp-user-vis-label', { 'is-active is-public': isPublic }],
              disabled: isBusy,
              onClick: () => handleTogglePublicVisit(row, true),
            },
            t('apps.itemGroupManage.visibilityShared'),
          ),
        ])
      },
    },
    {
      title: t('common.nikeName'),
      key: 'name',
    },
    {
      title: t('adminSettingUsers.role'),
      key: 'role',
      render(row) {
        switch (row.role) {
          case AdminAuthRole.admin:
            return h(NTag, { size: 'small', type: 'info', bordered: false }, { default: () => t('common.role.admin') })
          case AdminAuthRole.regularUser:
            return h(NTag, { size: 'small', bordered: false }, { default: () => t('common.role.regularUser') })
          default:
            return '-'
        }
      },
    },
    {
      title: t('common.action'),
      key: 'action',
      width: 96,
      render(row) {
        const isRowToggling = togglingPublicUserId.value === row.id
        const lastAdmin = isLastAdmin(row)
        const deleteDisabled = isRowToggling || lastAdmin
        const deleteTitle = lastAdmin ? t('apiErrorMsg.keepOneAdmin') : t('common.delete')
        return h('div', { class: 'flex items-center gap-2' }, [
          h(
            NButton,
            {
              'size': 'tiny',
              'secondary': true,
              'disabled': isRowToggling,
              'title': t('common.edit'),
              'aria-label': t('common.edit'),
              'onClick': () => update(row),
            },
            { icon: () => h(SvgIcon, { icon: 'lucide:square-pen' }) },
          ),
          h(
            NButton,
            {
              'size': 'tiny',
              'secondary': true,
              'type': lastAdmin ? undefined : 'error',
              'disabled': deleteDisabled,
              'title': deleteTitle,
              'aria-label': deleteTitle,
              'onClick': () => {
                if (deleteDisabled)
                  return
                dialog.warning({
                  title: t('common.warning'),
                  content: t('adminSettingUsers.deletePromptContent', { name: row.name, username: row.username }),
                  positiveText: t('common.confirm'),
                  negativeText: t('common.cancel'),
                  transformOrigin: 'center',
                  onPositiveClick: () => {
                    deletes([row.id as number])
                  },
                })
              },
            },
            { icon: () => h(SvgIcon, { icon: 'lucide:trash-2' }) },
          ),
        ])
      },
    },
  ]
}

const columns = computed<DataTableColumns<User.Info>>(() => createColumns({
  update(row: User.Info) {
    editUserUserInfo.value = { ...row }
    editUserDialogShow.value = true
  },
}))

const userPageSizes = [10, 30, 50, 100]

const pagination = reactive({
  page: 1,
  pageSize: 10,
  itemCount: 0,
})

function handlePageChange(page: number) {
  pagination.page = page
  getList(page)
}

function handlePageSizeChange(pageSize: number) {
  pagination.pageSize = pageSize
  pagination.page = 1
  getList(1)
}

function handleSearchEnter(e: KeyboardEvent) {
  if (isImeComposing(e))
    return
  handleSearch()
}

function handleSearch() {
  pagination.page = 1
  getList(1)
}

function handleAdd() {
  editUserUserInfo.value = {}
  editUserDialogShow.value = true
}

function handleDone() {
  editUserDialogShow.value = false
  message.success(t('common.success'))
  getList(null)
  // 修改其他账号资料/密码会重置其服务端 token，强制巡检一次以同步或清理本地账号池
  void syncSavedAccountPoolSessions(true)
}

let userListSeq = 0

async function getList(page: number | null) {
  const seq = ++userListSeq
  tableIsLoading.value = true
  try {
    const req: AdminUserManage.GetListRequest = {
      page: page || pagination.page,
      limit: pagination.pageSize,
    }
    const kw = keyword.value.trim()
    if (kw)
      req.keyword = kw

    const { code, data } = await usersGetList<Common.ListResponse<User.Info[]> & { adminCount?: number; totalCount?: number }>(req)
    if (seq !== userListSeq)
      return
    if (code === 0) {
      pagination.itemCount = data.count || 0
      userList.value = data.list || []
      if (typeof data.adminCount === 'number') {
        totalAdminCount.value = data.adminCount
      }
      else if (!kw && req.page === 1 && userList.value.length >= pagination.itemCount) {
        totalAdminCount.value = userList.value.filter(
          u => u.role === AdminAuthRole.admin && (u.status === undefined || u.status === 1),
        ).length
      }
      if (typeof data.totalCount === 'number')
        syncTotalUserCount(data.totalCount)
      else if (!kw)
        syncTotalUserCount(data.count || 0)
    }
  }
  catch {
    // v3.5 #27：请求超时/失败不再停在 No Data + 一直转圈（全局请求已有 20 秒超时），提示可以重试
    if (seq === userListSeq)
      message.warning('账号列表加载失败（服务器响应慢或连接中断），可以点搜索/刷新重试')
  }
  finally {
    if (seq === userListSeq)
      tableIsLoading.value = false
  }
}

async function deletes(ids: number[]) {
  const deletedTargets = ids.map((id) => {
    const matched = userList.value.find(u => u.id === id)
    return {
      id,
      username: matched?.username,
    }
  })
  const res = await usersDeletes(ids)
  if (res.code === 0) {
    if (publicVisitUserId.value && ids.includes(publicVisitUserId.value)) {
      publicVisitMutationVer += 1
      publicVisitUserId.value = null
      authStore.setPublicVisitEnabled(false)
    }
    if (typeof res.data?.remainingUserCount === 'number')
      syncTotalUserCount(res.data.remainingUserCount)
    if (res.data?.multiAccountSwitch === false) {
      multiAccountSwitchMutationVer += 1
      multiAccountSwitch.value = false
      authStore.setMultiAccountSwitch(false)
    }

    // 同步清理本地多账号池中被删除的账号，防止重新开启多账号切换后残留已删幽灵账号
    let activeRemovalOutcome: ReturnType<typeof authStore.removeAccountByIdentity> | null = null
    for (const target of deletedTargets) {
      const outcome = authStore.removeAccountByIdentity(target)
      if (outcome.wasActive)
        activeRemovalOutcome = outcome
    }

    if (activeRemovalOutcome) {
      userStore.resetUserInfo()
      clearCrossAccountLocalCache()
      if (activeRemovalOutcome.nextAction === 'switched' || activeRemovalOutcome.nextAction === 'public') {
        window.location.reload()
        return
      }
      if (activeRemovalOutcome.nextAction === 'login') {
        await router.push({ path: '/login' })
        return
      }
    }

    message.success(t('common.deleteSuccess'))
    getList(null)
  }
  else if (!isApiErrorNotified(res)) {
    message.error(res.msg || t('common.deleteFail'))
  }
}

onMounted(() => {
  const initPublicVer = publicVisitMutationVer
  const initMultiVer = multiAccountSwitchMutationVer
  const initSloganVer = sloganMutationVer
  getSlogan().then(({ code, data }) => {
    if (initSloganVer !== sloganMutationVer || savingSlogan.value)
      return
    if (code === 0 && data) {
      const nextPanel = sanitizeSloganText(data.panelSlogan, PANEL_SLOGAN_MAX_LENGTH)
      const nextExt = sanitizeSloganText(data.extensionSlogan, EXTENSION_SLOGAN_MAX_LENGTH)
      appStore.setSlogans({ panelSlogan: nextPanel, extensionSlogan: nextExt })
      if (activeSloganField.value !== 'panel')
        panelSloganDraft.value = nextPanel || panelDefaultSlogan.value
      if (activeSloganField.value !== 'extension')
        extensionSloganDraft.value = nextExt || extensionDefaultSlogan.value
    }
  }).catch(() => {})
  getPublicVisitUser<User.Info>().then(({ code, data }) => {
    if (initPublicVer !== publicVisitMutationVer)
      return
    if (code === 0) {
      publicVisitUserId.value = data?.id || null
      authStore.setPublicVisitEnabled(Boolean(data?.id && (data.status === undefined || data.status === 1)))
    }
    else if (code === 1202) {
      publicVisitUserId.value = null
      authStore.setPublicVisitEnabled(false)
    }
  }).catch(() => {})
  getMultiAccountSwitch().then(({ code, data }) => {
    if (initMultiVer !== multiAccountSwitchMutationVer || togglingMultiAccount.value)
      return
    if (code === 0) {
      if (typeof data?.totalUserCount === 'number' && totalUserCount.value === null)
        syncTotalUserCount(data.totalUserCount)
      if (typeof data?.enabled === 'boolean') {
        const nextEnabled = isSingleAccountOnly.value ? false : data.enabled
        multiAccountSwitch.value = nextEnabled
        authStore.setMultiAccountSwitch(nextEnabled)
      }
    }
  }).catch(() => {})
  getList(1)
})
</script>

<template>
  <div class="sp-users-wrap">
    <!-- 全站 Slogan 设置卡片（仅管理员可修改，全局生效） -->
    <section class="sp-users-slogan-card">
      <div class="sp-users-slogan-head">
        <div class="sp-users-slogan-head-left">
          <h3 class="sp-users-slogan-title">
            {{ $t('adminSettingUsers.sloganTitle') }}
          </h3>
          <span class="sp-users-slogan-desc">{{ $t('adminSettingUsers.sloganDesc') }}</span>
        </div>
        <div class="sp-users-slogan-actions">
          <button
            type="button"
            class="sp-users-reset-link"
            :disabled="!hasCustomSlogan || savingSlogan"
            @click="handleResetDefaultSlogans"
          >
            <span>{{ $t('adminSettingUsers.sloganResetDefault') }}</span>
            <svg
              viewBox="0 0 16 16"
              fill="none"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linecap="round"
              stroke-linejoin="round"
              class="sp-users-reset-arrow"
              aria-hidden="true"
            >
              <path d="M6 3.75 10.25 8 6 12.25" />
            </svg>
          </button>
          <NButton
            type="primary"
            size="small"
            :loading="savingSlogan"
            @click="handleSaveSlogans"
          >
            {{ $t('common.save') }}
          </NButton>
        </div>
      </div>

      <div class="sp-users-slogan-grid">
        <div class="sp-users-slogan-field">
          <span class="sp-users-slogan-label">{{ $t('adminSettingUsers.panelSloganLabel') }}</span>
          <NInput
            v-model:value="panelSloganDraft"
            size="small"
            clearable
            :maxlength="PANEL_SLOGAN_MAX_LENGTH"
            :placeholder="panelDefaultSlogan"
            :input-props="{ 'aria-label': $t('adminSettingUsers.panelSloganLabel') }"
            @focus="activeSloganField = 'panel'"
            @blur="handleSloganBlur('panel')"
            @keydown.enter="handleSloganEnter('panel', $event)"
          />
        </div>
        <div class="sp-users-slogan-field">
          <span class="sp-users-slogan-label">{{ $t('adminSettingUsers.extensionSloganLabel') }}</span>
          <NInput
            v-model:value="extensionSloganDraft"
            size="small"
            clearable
            :maxlength="EXTENSION_SLOGAN_MAX_LENGTH"
            :placeholder="extensionDefaultSlogan"
            :input-props="{ 'aria-label': $t('adminSettingUsers.extensionSloganLabel') }"
            @focus="activeSloganField = 'extension'"
            @blur="handleSloganBlur('extension')"
            @keydown.enter="handleSloganEnter('extension', $event)"
          />
        </div>
      </div>
    </section>

    <div class="sp-users-toolbar">
      <div class="sp-users-toolbar-left">
        <div class="flex items-center gap-2 flex-1 max-w-[300px]">
          <NInput
            v-model:value="keyword"
            size="small"
            clearable
            :input-props="{ type: 'search', enterkeyhint: 'search', autocorrect: 'off', autocapitalize: 'none', spellcheck: false }"
            :placeholder="$t('adminSettingUsers.searchPlaceholder')"
            @keydown.enter="handleSearchEnter"
            @clear="handleSearch"
          />
          <NButton size="small" secondary @click="handleSearch">
            {{ $t('common.search') }}
          </NButton>
        </div>

        <NTooltip :disabled="!isSingleAccountOnly" placement="top">
          <template #trigger>
            <div class="sp-users-multi-switch" :class="{ 'is-disabled': isSingleAccountOnly }">
              <span class="sp-users-multi-switch-label">{{ $t('adminSettingUsers.multiAccountSwitch') }}</span>
              <NSwitch
                :value="multiAccountSwitch"
                size="small"
                :loading="togglingMultiAccount"
                :disabled="isMultiAccountSwitchDisabled"
                :aria-label="$t('adminSettingUsers.multiAccountSwitch')"
                @update:value="handleToggleMultiAccountSwitch"
              />
            </div>
          </template>
          {{ $t('adminSettingUsers.multiAccountNeedTwoUsers') }}
        </NTooltip>
      </div>

      <NButton type="primary" size="small" @click="handleAdd">
        <template #icon>
          <SvgIcon icon="lucide:user-plus" />
        </template>
        {{ $t('common.add') }}
      </NButton>
    </div>

    <div class="sp-users-list-section">
      <div class="sp-users-switch-desc">
        {{ $t('adminSettingUsers.multiAccountSwitchDesc') }}
      </div>
      <div class="sp-users-table-card">
        <NDataTable
          :columns="columns"
          :data="userList"
          :pagination="false"
          :bordered="false"
          :loading="tableIsLoading"
          :remote="true"
        />
      </div>
    </div>

    <AppPagination
      :page="pagination.page"
      :page-size="pagination.pageSize"
      :item-count="pagination.itemCount"
      :page-sizes="userPageSizes"
      :bordered="false"
      @update:page="handlePageChange"
      @update:page-size="handlePageSizeChange"
    />

    <EditUser v-model:visible="editUserDialogShow" :user-info="editUserUserInfo" @done="handleDone" />
  </div>
</template>

<style scoped>
.sp-users-wrap {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.sp-users-slogan-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 0 0 16px;
  border-bottom: 1px solid var(--sp-border);
}

.sp-users-slogan-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.sp-users-slogan-head-left {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
  min-width: 0;
}

.sp-users-slogan-title {
  margin: 0;
  font-size: 13.5px;
  font-weight: 600;
  line-height: 1.4;
  color: var(--sp-ink);
}

.sp-users-slogan-desc {
  font-size: 12px;
  line-height: 1.45;
  color: var(--sp-ink-muted);
}

.sp-users-slogan-actions {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  flex-shrink: 0;
}

.sp-users-reset-link {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 4px 2px;
  border: none;
  background: transparent;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--sp-ink-secondary);
  cursor: pointer;
  white-space: nowrap;
  transition: color var(--sp-dur-fast) var(--sp-ease), opacity var(--sp-dur-fast) var(--sp-ease);
}

.sp-users-reset-link:hover:not(:disabled) {
  color: var(--sp-accent);
}

.sp-users-reset-link:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.sp-users-reset-arrow {
  width: 13px;
  height: 13px;
  flex-shrink: 0;
}

.sp-users-slogan-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.38fr) minmax(0, 1fr);
  gap: 12px;
}

.sp-users-slogan-field {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.sp-users-slogan-label {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--sp-ink-secondary);
  white-space: nowrap;
  flex-shrink: 0;
}

@media (max-width: 720px) {
  .sp-users-slogan-grid {
    grid-template-columns: minmax(0, 1fr);
    gap: 8px;
  }
}

.sp-users-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.sp-users-toolbar-left {
  display: flex;
  align-items: center;
  gap: 16px;
  flex: 1 1 320px;
  min-width: 0;
  flex-wrap: wrap;
}

.sp-users-multi-switch {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.sp-users-multi-switch-label {
  font-size: 13px;
  font-weight: 500;
  line-height: 1.2;
  color: var(--sp-ink-secondary);
  white-space: nowrap;
  user-select: none;
  transition: color var(--sp-dur-fast) var(--sp-ease), opacity var(--sp-dur-fast) var(--sp-ease);
}

.sp-users-multi-switch.is-disabled {
  cursor: not-allowed;
}

.sp-users-multi-switch.is-disabled .sp-users-multi-switch-label {
  color: var(--sp-ink-muted);
  opacity: 0.65;
}

.sp-users-list-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.sp-users-switch-desc {
  font-size: 12px;
  line-height: 1.5;
  color: var(--sp-ink-muted);
}

.sp-users-table-card {
  border: 1px solid var(--sp-border);
  border-radius: var(--sp-ui-radius);
  background-color: var(--sp-surface);
  overflow: hidden;
}

.sp-users-table-card :deep(.n-data-table-wrapper) {
  border-radius: inherit;
}

.sp-users-table-card :deep(.n-data-table-tr:last-child .n-data-table-td) {
  border-bottom: none;
}

.sp-users-wrap :deep(.sp-user-visibility-switch) {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  flex-shrink: 0;
}

.sp-users-wrap :deep(.sp-user-vis-label) {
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

.sp-users-wrap :deep(.sp-user-vis-label:hover:not(:disabled)) {
  color: var(--sp-ink);
}

.sp-users-wrap :deep(.sp-user-vis-label.is-active) {
  color: var(--sp-ink);
  font-weight: 500;
}

.sp-users-wrap :deep(.sp-user-vis-label.is-active.is-public) {
  color: var(--sp-accent);
}

.sp-users-wrap :deep(.sp-user-vis-label:disabled) {
  cursor: not-allowed;
  opacity: 0.55;
}
</style>
