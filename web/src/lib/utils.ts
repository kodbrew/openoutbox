import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

/** A path inside the app, without the /admin base the server mounts it under. */
export function appPath(p: string) {
  if (p === '/admin') return '/'
  return p.startsWith('/admin/') ? p.slice('/admin'.length) : p
}

/** A return path from the address bar, kept inside the app (no other origin, no protocol-relative URL). */
export function safeReturn(r?: string) {
  const p = r ? appPath(r) : ''
  return p.startsWith('/') && !p.startsWith('//') && !p.includes('\\') && !p.startsWith('/login') ? p : '/'
}
