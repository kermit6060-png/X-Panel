<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { NConfigProvider } from 'naive-ui'
import { GlobalTooltip, NaiveProvider } from '@/components/common'
import { useTheme } from '@/hooks/useTheme'
import { useLanguage } from '@/hooks/useLanguage'
import { installFloatingDismissGuard } from '@/utils/floatingDismissGuard'

const { theme, themeOverrides } = useTheme()
const { language, dateLocale } = useLanguage()

let disposeFloatingDismissGuard: (() => void) | null = null

onMounted(() => {
  disposeFloatingDismissGuard = installFloatingDismissGuard()
})

onBeforeUnmount(() => {
  disposeFloatingDismissGuard?.()
  disposeFloatingDismissGuard = null
})
</script>

<template>
  <NConfigProvider
    class="h-full"
    :theme="theme"
    :theme-overrides="themeOverrides"
    :locale="language"
    :date-locale="dateLocale"
  >
    <NaiveProvider>
      <RouterView />
      <GlobalTooltip />
    </NaiveProvider>
  </NConfigProvider>
</template>
