import { http } from './request'

export interface RecordingMeta {
  recording_id: string
  domain: string
  node: string
  call_id: string
  leg_id: string
  user_id?: number
  device_number?: string
  status: 'recording' | 'completed' | 'failed' | 'interrupted' | 'missing' | 'purged' | string
  available: boolean
  started_at?: string
  stopped_at?: string
  size_bytes: number
  error?: string
  purged_at?: string
}

export interface RecordingTicketResponse {
  ticket: string
  expires_at: string
  stream_url: string
}

export function getRecording(recordingId: string): Promise<RecordingMeta> {
  return http.get<RecordingMeta>(`/recordings/${encodeURIComponent(recordingId)}`)
}

export function issueRecordingTicket(
  recordingId: string,
  download = false,
): Promise<RecordingTicketResponse> {
  return http.post<RecordingTicketResponse>(
    `/recordings/${encodeURIComponent(recordingId)}/ticket`,
    { download },
  )
}
