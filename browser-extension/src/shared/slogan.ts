export const EXTENSION_SLOGAN_MAX_LENGTH = 40

export function sanitizeExtensionSlogan(raw: unknown): string {
  if (typeof raw !== 'string' || !raw)
    return ''
  // eslint-disable-next-line no-control-regex
  const cleaned = raw.replace(/[\r\n\t]+/g, ' ').replace(/[\x00-\x1F\x7F]+/g, '').trim()
  if (!cleaned)
    return ''
  const chars = Array.from(cleaned)
  if (chars.length > EXTENSION_SLOGAN_MAX_LENGTH)
    return chars.slice(0, EXTENSION_SLOGAN_MAX_LENGTH).join('').trim()
  return cleaned
}
