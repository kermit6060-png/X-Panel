import { defineStore } from 'pinia'
import { darkTheme, lightTheme } from 'naive-ui'
import type { AppState, Language, Theme } from './helper'
import { defaultSetting, getLocalSetting, removeLocalState, setLocalSetting } from './helper'
import { EXTENSION_SLOGAN_MAX_LENGTH, PANEL_SLOGAN_MAX_LENGTH, sanitizeSloganText } from '@/utils/slogan'
import { store } from '@/store'

export const useAppStore = defineStore('app-store', {
  state: (): AppState => getLocalSetting(),
  actions: {
    setSiderCollapsed(collapsed: boolean) {
      this.siderCollapsed = collapsed
      this.recordState()
    },

    setTheme(theme: Theme) {
      this.theme = theme
      this.recordState()
    },

    setLanguage(language: Language) {
      if (this.language !== language) {
        this.language = language
        this.recordState()
      }
    },

    setSlogans(slogans: { panelSlogan?: string; extensionSlogan?: string }) {
      let changed = false
      if (typeof slogans.panelSlogan === 'string') {
        const nextPanel = sanitizeSloganText(slogans.panelSlogan, PANEL_SLOGAN_MAX_LENGTH)
        if (this.panelSlogan !== nextPanel) {
          this.panelSlogan = nextPanel
          changed = true
        }
      }
      if (typeof slogans.extensionSlogan === 'string') {
        const nextExt = sanitizeSloganText(slogans.extensionSlogan, EXTENSION_SLOGAN_MAX_LENGTH)
        if (this.extensionSlogan !== nextExt) {
          this.extensionSlogan = nextExt
          changed = true
        }
      }
      if (changed)
        this.recordState()
    },

    getTheme() {
      if (this.theme === 'auto') {
        const isDark = typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches
        return isDark ? darkTheme : lightTheme
      }
      return this.theme === 'dark' ? darkTheme : lightTheme
    },

    recordState() {
      setLocalSetting(this.$state)
    },

    removeToken() {
      this.$state = defaultSetting()
      removeLocalState()
    },
  },
})

export function useAppStoreWithOut() {
  return useAppStore(store)
}
