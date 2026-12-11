export const PANEL_SLOGAN_MAX_LENGTH = 80
export const EXTENSION_SLOGAN_MAX_LENGTH = 40

export function sanitizeSloganText(raw?: unknown, maxLength = PANEL_SLOGAN_MAX_LENGTH): string {
  if (typeof raw !== 'string' || !raw || maxLength <= 0)
    return ''
  // eslint-disable-next-line no-control-regex
  const cleaned = raw.replace(/[\r\n\t]+/g, ' ').replace(/[\x00-\x1F\x7F]+/g, '').trim()
  if (!cleaned)
    return ''
  const chars = Array.from(cleaned)
  if (chars.length > maxLength)
    return chars.slice(0, maxLength).join('').trim()
  return cleaned
}
