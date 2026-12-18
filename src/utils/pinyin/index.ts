// 轻量拼音（v3.4）：GB2312 常用汉字 → 无声调拼音，外加繁体→简体。不依赖 pinyin-pro（原 localSearch.ts 引用了
// 但 package.json 里没有，命令面板拼音搜索实际不可用：QA「shipin」「sp」搜不到）。数据由 gen.py 生成，约 40KB。
import { PINYIN_TABLE, T2S_PAIRS } from './pinyinData'

let charMap: Map<string, string> | null = null
let t2s: Map<string, string> | null = null

function ensure() {
  if (charMap)
    return
  charMap = new Map()
  for (const [py, chars] of Object.entries(PINYIN_TABLE)) {
    for (const ch of chars) {
      if (!charMap.has(ch))
        charMap.set(ch, py)
    }
  }
  t2s = new Map()
  const arr = Array.from(T2S_PAIRS)
  for (let i = 0; i + 1 < arr.length; i += 2)
    t2s.set(arr[i], arr[i + 1])
}

/** 繁体转简体（逐字） */
export function toSimplified(s: string): string {
  ensure()
  return Array.from(s || '').map(ch => t2s!.get(ch) ?? ch).join('')
}

const HAN = /[\u4E00-\u9FFF]/

/**
 * 每个字的拼音数组。汉字给拼音；连续的英文/数字合成一段（小写）；其它字符丢弃。
 * 「AI工具」→ ['ai', 'gong', 'ju']
 */
export function pinyinWords(s: string): string[] {
  ensure()
  const out: string[] = []
  let latin = ''
  for (const raw of Array.from(toSimplified(String(s || '').toLowerCase()))) {
    if (HAN.test(raw)) {
      if (latin) {
        out.push(latin)
        latin = ''
      }
      const py = charMap!.get(raw)
      if (py)
        out.push(py)
    }
    else if (/[a-z0-9]/.test(raw)) {
      latin += raw
    }
    else if (latin) {
      out.push(latin)
      latin = ''
    }
  }
  if (latin)
    out.push(latin)
  return out
}

/** 全拼（无空格）与首字母 */
export function pinyinOf(s: string): { full: string, initials: string } {
  const w = pinyinWords(s)
  return { full: w.join(''), initials: w.map(x => x[0] ?? '').join('') }
}

export function hasHan(s: string) {
  return HAN.test(s || '')
}
