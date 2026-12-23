import dayjs from 'dayjs'
import timezone from 'dayjs/plugin/timezone'
import utc from 'dayjs/plugin/utc'

dayjs.extend(utc)
dayjs.extend(timezone)

let systemTimezone: string | undefined

function pad(value: number, length = 2): string {
  return String(value).padStart(length, '0')
}

export function isUsableTimezone(zone?: string): boolean {
  if (!zone || zone === 'Local') return false
  try {
    dayjs().tz(zone)
    return true
  } catch {
    return false
  }
}

export function setSystemTimezone(zone?: string): void {
  systemTimezone = isUsableTimezone(zone) ? zone : undefined
}

export function getSystemTimezone(): string | undefined {
  return systemTimezone
}

function localOffsetString(minutes: number): string {
  const sign = minutes >= 0 ? '+' : '-'
  const abs = Math.abs(minutes)
  return `${sign}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`
}

function offsetStringFor(date: Date): string {
  return localOffsetString(-date.getTimezoneOffset())
}

/** Current wall-clock date in the server system time zone, represented with
 * browser-local components so the Element Plus picker shows system time. */
export function systemNowWall(): Date {
  const zone = getSystemTimezone()
  if (zone && isUsableTimezone(zone)) {
    const z = dayjs().tz(zone)
    return new Date(z.year(), z.month(), z.date(), z.hour(), z.minute(), z.second(), z.millisecond())
  }
  return new Date()
}

/** Convert an instant (RFC3339 offset or Date) to wall-clock components in the
 * server system time zone. */
export function instantToWallDate(value: string | Date | number): Date {
  const parsed = dayjs(value)
  if (!parsed.isValid()) return new Date(Number.NaN)
  const zone = getSystemTimezone()
  if (zone && isUsableTimezone(zone)) {
    const z = parsed.tz(zone)
    return new Date(z.year(), z.month(), z.date(), z.hour(), z.minute(), z.second(), z.millisecond())
  }
  return new Date(parsed.valueOf())
}

function wallString(date: Date): string {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

/** Format a wall-clock Date as RFC3339 with the server system time zone
 * offset, never as UTC Z unless the system zone really is UTC. */
export function wallDateToRFC3339(value: Date | string | number): string {
  if (typeof value === 'string' && value.trim() === '') return ''
  if (typeof value === 'string' && /(?:Z|[+-]\d\d:\d\d)$/.test(value.trim())) {
    const parsed = dayjs(value)
    if (!parsed.isValid()) return ''
    const zone = getSystemTimezone()
    if (zone && isUsableTimezone(zone)) {
      return parsed.tz(zone).format('YYYY-MM-DDTHH:mm:ssZ')
    }
    return parsed.format('YYYY-MM-DDTHH:mm:ssZ')
  }
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  const wall = wallString(date)
  const zone = getSystemTimezone()
  if (zone && isUsableTimezone(zone)) {
    return dayjs.tz(wall, zone).format('YYYY-MM-DDTHH:mm:ssZ')
  }
  return `${wall}${offsetStringFor(date)}`
}

export function formatInSystemTime(value: string | Date | number | null | undefined, format: string): string {
  if (value === null || value === undefined || value === '') return '-'
  const parsed = dayjs(value)
  if (!parsed.isValid() || parsed.year() <= 1) return '-'
  const zone = getSystemTimezone()
  if (zone && isUsableTimezone(zone)) {
    return parsed.tz(zone).format(format)
  }
  return parsed.format(format)
}

/** Shift an RFC3339 instant by amount/unit while formatting in the system
 * time zone. */
export function addToRFC3339(value: string, amount: number, unit: 'day' | 'hour' = 'day'): string {
  const parsed = dayjs(value)
  if (!parsed.isValid()) return ''
  const zone = getSystemTimezone()
  if (zone && isUsableTimezone(zone)) {
    return parsed.tz(zone).add(amount, unit).format('YYYY-MM-DDTHH:mm:ssZ')
  }
  return parsed.add(amount, unit).format('YYYY-MM-DDTHH:mm:ssZ')
}
