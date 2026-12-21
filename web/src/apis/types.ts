export interface User {
  id: number
  domain: string
  username: string
  display_name?: string
  role: string
  primary_device_number?: string
  acd_enabled?: boolean
  enabled: boolean
  last_login_at?: string
}

export interface TokenResponse {
  access_token: string
  token_type: string
  expires_in: number
  refresh_token: string
  refresh_expires_in: number
  user: User
}

export interface ApiErrorBody {
  code: string
  message: string
  request_id?: string
}

export interface VersionResponse {
  version: string
}

export interface NodeStat {
  name: string
  addr: string
  connected: boolean
  writer_count: number
  last_event_at?: string
  last_event_before_disconnect?: string
  connected_at?: string
  disconnected_at?: string
  reconnect_count: number
}

export interface SystemStatus {
  version: string
  uptime_seconds: number
  nodes: NodeStat[]
  active_call_count: number
}

export interface ConfigStatus {
  generation: number
  loaded_at?: string
  device_count: number
  inbound_route_count: number
  trunk_count: number
  outbound_route_count: number
  queue_count: number
  last_attempt_at?: string
  last_error: string
  consecutive_failures: number
  stale: boolean
  recovery_pending: boolean
  recovery_base_generation: number
  last_recovery_at?: string
  last_recovery_error: string
}

export interface ConfigReloadResponse {
  result: string
  profile: string
}
