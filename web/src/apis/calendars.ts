import { http } from './request'
import type { CalendarItem, CalendarWriteRequest } from './types'

export interface CalendarListQuery {
  enabled?: boolean
}

export async function listCalendars(query: CalendarListQuery = {}): Promise<CalendarItem[]> {
  const data = await http.get<{ items: CalendarItem[]; total: number }>('/calendars', {
    params: query.enabled === undefined ? undefined : { enabled: query.enabled },
  })
  return data.items ?? []
}

export function getCalendar(name: string): Promise<CalendarItem> {
  return http.get<CalendarItem>(`/calendars/${encodeURIComponent(name)}`)
}

export function createCalendar(body: CalendarWriteRequest): Promise<CalendarItem> {
  return http.post<CalendarItem>('/calendars', body)
}

export function updateCalendar(name: string, body: CalendarWriteRequest): Promise<CalendarItem> {
  return http.put<CalendarItem>(`/calendars/${encodeURIComponent(name)}`, body)
}

export function deleteCalendar(name: string): Promise<void> {
  return http.delete<void>(`/calendars/${encodeURIComponent(name)}`)
}
