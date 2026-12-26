import { ApiError, http } from './request'
import { getAccessToken, refreshAccessToken } from './session'
import type {
  CallerEntry,
  CallerList,
  CallerListEntriesResponse,
  CallerListWriteRequest,
} from './types'

export interface CallerEntryQuery {
  q?: string
  limit?: number
  offset?: number
}

export async function listCallerLists(query: { enabled?: boolean } = {}): Promise<CallerList[]> {
  const data = await http.get<{ items: CallerList[]; total: number }>('/caller-lists', {
    params: query.enabled === undefined ? undefined : { enabled: query.enabled },
  })
  return data.items ?? []
}

export function getCallerList(name: string): Promise<CallerList> {
  return http.get<CallerList>(`/caller-lists/${encodeURIComponent(name)}`)
}

export function createCallerList(body: CallerListWriteRequest): Promise<CallerList> {
  return http.post<CallerList>('/caller-lists', body)
}

export function updateCallerList(name: string, body: CallerListWriteRequest): Promise<CallerList> {
  return http.put<CallerList>(`/caller-lists/${encodeURIComponent(name)}`, body)
}

export function deleteCallerList(name: string): Promise<void> {
  return http.delete<void>(`/caller-lists/${encodeURIComponent(name)}`)
}

export async function listCallerEntries(
  name: string,
  query: CallerEntryQuery = {},
): Promise<CallerListEntriesResponse> {
  const params: Record<string, string | number> = {}
  if (query.q?.trim()) params.q = query.q.trim()
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  const data = await http.get<CallerListEntriesResponse>(
    `/caller-lists/${encodeURIComponent(name)}/entries`,
    { params },
  )
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

export interface CallerEntriesWriteResult {
  result: string
  added?: number
  updated?: number
  list?: CallerList
}

export function addCallerEntries(name: string, entries: CallerEntry[]): Promise<CallerEntriesWriteResult> {
  return http.post<CallerEntriesWriteResult>(
    `/caller-lists/${encodeURIComponent(name)}/entries`,
    { entries },
  )
}

export function replaceCallerEntries(name: string, entries: CallerEntry[]): Promise<CallerList> {
  return http.put<CallerList>(
    `/caller-lists/${encodeURIComponent(name)}/entries`,
    { entries },
  )
}

export function deleteCallerEntry(name: string, number: string): Promise<void> {
  return http.delete<void>(
    `/caller-lists/${encodeURIComponent(name)}/entries/${encodeURIComponent(number)}`,
  )
}

export interface ImportCallerEntriesResult {
  result: string
  mode: string
  count: number
  added: number
  updated: number
  list?: CallerList
}

export function importCallerEntries(
  name: string,
  csv: string,
  mode: 'replace' | 'append',
): Promise<ImportCallerEntriesResult> {
  return http.post<ImportCallerEntriesResult>(
    `/caller-lists/${encodeURIComponent(name)}/import`,
    { csv },
    { params: { mode } },
  )
}

export async function exportCallerListCsv(name: string): Promise<string> {
  const url = `/api/v1/caller-lists/${encodeURIComponent(name)}/export`
  const request = (token: string) =>
    fetch(url, {
      headers: token ? { Authorization: `Bearer ${token}` } : undefined,
    })
  let response = await request(getAccessToken())
  if (response.status === 401) {
    const token = await refreshAccessToken()
    if (token) response = await request(token)
  }
  if (!response.ok) {
    let body: { code?: string; message?: string; request_id?: string } = {}
    try {
      body = await response.json()
    } catch {
      // non-JSON error body
    }
    throw new ApiError(response.status, body)
  }
  return response.text()
}
