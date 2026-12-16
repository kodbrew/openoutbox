// Times for the API: RFC 3339 in UTC, or nothing. The API refuses an empty string, so an unset time is left out.

/** A <input type="datetime-local"> value (local time) as RFC 3339 UTC, or undefined when empty or invalid. */
export function localToRFC3339(v: string | undefined | null): string | undefined {
  if (!v) return undefined
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return undefined
  return toRFC3339(d)
}

export function toRFC3339(d: Date): string {
  return d.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

/** An RFC 3339 time as a datetime-local value (local time, minutes). */
export function rfc3339ToLocal(v: string | undefined | null): string {
  if (!v) return ''
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return ''
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

/** Drops the keys whose value is undefined, null or "" (a JSON body the API accepts). */
export function compact<T extends Record<string, unknown>>(o: T): Partial<T> {
  const out: Partial<T> = {}
  for (const [k, v] of Object.entries(o)) if (v !== undefined && v !== null && v !== '') (out as Record<string, unknown>)[k] = v
  return out
}
