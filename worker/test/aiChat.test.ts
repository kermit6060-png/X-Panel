import { describe, expect, test } from 'vitest'
import { filterHitsByReply } from '../src/aiChat'

describe('filterHitsByReply', () => {
  const hits = [
    { id: 1, title: 'IP纯净度', url: 'https://scamalytics.com/' },
    { id: 2, title: 'Iconify', url: 'https://icon-sets.iconify.design/' },
    { id: 3, title: '娃娃工具', url: 'https://www.iamwawa.cn/' },
  ]
  test('keeps only mentioned hits, in reply order', () => {
    expect(filterHitsByReply('推荐《娃娃工具》和 Iconify 两个站', hits).map(h => h.id)).toEqual([3, 2])
  })
  test('no mention, no cards', () => {
    expect(filterHitsByReply('没有提到任何站', hits)).toEqual([])
  })
})
