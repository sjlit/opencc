import { ApiError, http } from './request'
import { getAccessToken, refreshAccessToken } from './session'

export interface ReportRangeQuery {
  from: string
  to: string
  tz?: string
}

export interface CallReportQuery extends ReportRangeQuery {
  interval?: 'hour' | 'day'
  direction?: string
}

export interface QueueReportQuery extends ReportRangeQuery {
  interval?: 'hour' | 'day'
  queue_name?: string
}

export interface AgentReportQuery extends ReportRangeQuery {
  user_id?: number
}

export interface CallSummary {
  total: number
  answered: number
  unanswered: number
  system_answered: number
  total_bill_seconds: number
  total_agent_talk_seconds: number
  answered_bill_seconds: number
  answered_agent_talk_seconds: number
  avg_bill_seconds: number
  avg_agent_talk_seconds: number
}

export interface CallBucket extends Omit<CallSummary, 'avg_bill_seconds' | 'avg_agent_talk_seconds'> {
  bucket: string
  bucket_start_epoch: number
  avg_bill_seconds: number
  avg_agent_talk_seconds: number
}

export interface CallReport {
  from: string
  to: string
  interval: string
  timezone: string
  summary: CallSummary
  series: CallBucket[]
}

export interface QueueStats {
  offered: number
  finished: number
  unfinished: number
  answered: number
  abandoned: number
  timeout: number
  overflow: number
  unavailable: number
  canceled: number
  node_restart: number
  interrupted: number
  other: number
  answered_within_target: number
  service_level_pct: number
  answer_rate_pct: number
  abandonment_rate_pct: number
  avg_wait_seconds: number
  avg_answered_wait_seconds: number
  max_wait_seconds: number
  by_result?: Record<string, number>
}

export interface QueueRow extends QueueStats {
  queue_name: string
}

export interface QueueBucket extends QueueStats {
  bucket: string
  bucket_start_epoch: number
}

export interface QueueReport {
  from: string
  to: string
  interval: string
  timezone: string
  summary: QueueStats
  queues: QueueRow[]
  series: QueueBucket[]
}

export interface AgentRow {
  user_id: number
  username?: string
  display_name?: string
  logged_in_seconds: number
  idle_seconds: number
  unavailable_seconds: number
  paused_seconds: number
  ringing_seconds: number
  talking_seconds: number
  wrap_up_seconds: number
  pause_reasons?: Record<string, number>
  occupancy_pct: number
  offered: number
  answered: number
  missed: number
  answered_calls: number
  talk_seconds: number
}

export interface AgentReport {
  from: string
  to: string
  timezone: string
  agents: AgentRow[]
  summary: AgentRow
}

export interface TimelineInterval {
  id: number
  device_number?: string
  state: string
  pause_reason?: string
  call_id?: string
  started_at: string
  started_epoch: number
  ended_at?: string
  ended_epoch?: number
  duration_seconds: number
  open?: boolean
  end_reason?: string
}

export interface TimelineReport {
  user_id: number
  from: string
  to: string
  intervals: TimelineInterval[]
  total: number
  limit: number
  offset: number
}

function cleanParams(params: Record<string, unknown>): Record<string, string | number> {
  const result: Record<string, string | number> = {}
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === '') continue
    if (typeof value === 'number' && !Number.isFinite(value)) continue
    result[key] = typeof value === 'string' ? value.trim() : (value as string | number)
    if (result[key] === '') delete result[key]
  }
  return result
}

export function getCallReport(query: CallReportQuery): Promise<CallReport> {
  return http.get<CallReport>('/reports/calls', {
    params: cleanParams({
      from: query.from,
      to: query.to,
      tz: query.tz,
      interval: query.interval,
      direction: query.direction,
    }),
  })
}

export function getQueueReport(query: QueueReportQuery): Promise<QueueReport> {
  return http.get<QueueReport>('/reports/queues', {
    params: cleanParams({
      from: query.from,
      to: query.to,
      tz: query.tz,
      interval: query.interval,
      queue_name: query.queue_name,
    }),
  })
}

export function getAgentReport(query: AgentReportQuery): Promise<AgentReport> {
  return http.get<AgentReport>('/reports/agents', {
    params: cleanParams({
      from: query.from,
      to: query.to,
      tz: query.tz,
      user_id: query.user_id,
    }),
  })
}

interface TimelineResponse {
  user_id: number
  from: string
  to: string
  items: TimelineInterval[]
  total: number
  limit: number
  offset: number
}

export async function getAgentTimeline(
  userId: number,
  query: ReportRangeQuery & { limit?: number; offset?: number },
): Promise<TimelineReport> {
  const data = await http.get<TimelineResponse>(`/reports/agents/${userId}/intervals`, {
    params: cleanParams({
      from: query.from,
      to: query.to,
      tz: query.tz,
      limit: query.limit,
      offset: query.offset,
    }),
  })
  return {
    user_id: data.user_id,
    from: data.from,
    to: data.to,
    intervals: data.items ?? [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? 0,
  }
}

function filenameFromDisposition(header: string | null, fallback: string): string {
  if (!header) return fallback
  const match = /filename="?([^";]+)"?/i.exec(header)
  return match?.[1] ?? fallback
}

async function downloadCSV(kind: 'calls' | 'queues' | 'agents', query: Record<string, unknown>): Promise<void> {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(cleanParams({ ...query, format: 'csv' }))) {
    params.set(key, String(value))
  }
  const url = `/api/v1/reports/${kind}?${params.toString()}`
  const request = (token: string) =>
    fetch(url, {
      method: 'GET',
      credentials: 'same-origin',
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    })
  let response = await request(getAccessToken())
  if (response.status === 401) {
    const token = await refreshAccessToken()
    if (token) response = await request(token)
  }
  if (!response.ok) {
    let body: Record<string, unknown> = {}
    try {
      body = (await response.json()) as Record<string, unknown>
    } catch {
      // ignore non-JSON errors
    }
    throw new ApiError(response.status, {
      code: typeof body.code === 'string' ? body.code : 'UNKNOWN',
      message: typeof body.message === 'string' ? body.message : '导出失败',
      request_id: typeof body.request_id === 'string' ? body.request_id : '',
    })
  }
  const blob = await response.blob()
  const filename = filenameFromDisposition(
    response.headers.get('Content-Disposition'),
    `${kind}-report.csv`,
  )
  const objectUrl = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = objectUrl
  link.download = filename
  document.body.appendChild(link)
  link.click()
  link.remove()
  URL.revokeObjectURL(objectUrl)
}

export function exportCallReport(query: CallReportQuery): Promise<void> {
  return downloadCSV('calls', query as unknown as Record<string, unknown>)
}

export function exportQueueReport(query: QueueReportQuery): Promise<void> {
  return downloadCSV('queues', query as unknown as Record<string, unknown>)
}

export function exportAgentReport(query: AgentReportQuery): Promise<void> {
  return downloadCSV('agents', query as unknown as Record<string, unknown>)
}
