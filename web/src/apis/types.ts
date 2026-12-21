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

export interface NodeSummary {
  name: string
  connected: boolean
}

export interface SystemNodesResponse {
  nodes: NodeSummary[]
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

// ---------------------------------------------------------------------------
// Agents / devices
// ---------------------------------------------------------------------------

export type AcdState = 'logged_out' | 'available' | 'paused' | 'wrap_up'

export interface AgentAssignment {
  queue_name: string
  call_id: string
  node?: string
  connect_id?: string
  device_number?: string
  offered_at: string
  answered_at?: string
  connected_at?: string
}

export interface AgentStats {
  answered: number
  missed: number
  talk_seconds: number
}

/** Runtime agent state shared by /agents and device.state.changed events. */
export interface AgentState {
  user_id: number
  domain: string
  username?: string
  display_name?: string
  acd_state: AcdState | string
  current_device_number?: string
  registered?: boolean
  registrar?: string
  pause_reason?: string
  state_since?: string
  wrap_up_until?: string
  next_eligible_at?: string
  last_assigned_at?: string
  last_call_ended_at?: string
  idle_since?: string
  assignment?: AgentAssignment
  stats?: AgentStats
  revision?: number
  queues?: string[]
}

export interface AgentsResponse {
  agents: AgentState[]
}

export interface AgentActionResponse {
  result: string
  agent: AgentState
}

export interface DeviceRegistration {
  registered: boolean
  contact?: string
  user_agent?: string
  profile?: string
  registrar?: string
  network_ip?: string
  network_port?: number
  registered_at?: string
  expires_at?: string
}

export interface DeviceUser {
  user_id: number
  acd_state: AcdState | string
}

export interface DeviceCall {
  call_id: string
  node: string
  domain?: string
  state: string
  direction?: string
  peer?: string
  leg_id: string
  leg_role?: string
  started_at: string
}

/** Device configuration returned by GET /devices (runtime fields optional). */
export interface DeviceConfig {
  domain: string
  number: string
  display_name: string
  call_timeout: number
  user_context: string
  caller_id_name?: string
  caller_id_number?: string
  enabled: boolean
  password_set: boolean
  revision: number
  created_at: string
  updated_at: string
  state?: string
  registration?: DeviceRegistration
  current_user?: DeviceUser
  current_call?: DeviceCall
}

export interface DevicesResponse {
  devices: DeviceConfig[]
}

// ---------------------------------------------------------------------------
// Queues
// ---------------------------------------------------------------------------

export interface QueueMember {
  user_id: number
  penalty: number
  enabled: boolean
}

export interface QueueDefinition {
  domain?: string
  name: string
  strategy: string
  max_wait_seconds: number
  ring_timeout_seconds: number
  retry_delay_seconds: number
  wrap_up_seconds: number
  max_waiting_calls: number
  service_level_target_seconds: number
  moh: string
  tts_engine: string
  tts_voice: string
  announce_template: string
  announce_interval_seconds: number
  enabled: boolean
  revision: number
  members?: QueueMember[]
}

export interface QueuesResponse {
  queues: QueueDefinition[]
}

export interface QueueAgentCounts {
  total: number
  available: number
  not_ready: number
  paused: number
  wrap_up: number
  busy: number
  logged_out: number
}

export interface QueueStats {
  enqueued: number
  answered: number
  abandoned: number
  canceled: number
  timeout: number
  overflow: number
  unavailable: number
  node_restart: number
}

export interface QueueState {
  domain: string
  name: string
  enabled: boolean
  strategy: string
  max_waiting_calls: number
  waiting_calls: number
  longest_wait_seconds: number
  assigned_agents: number
  agents: QueueAgentCounts
  stats: QueueStats
}

// ---------------------------------------------------------------------------
// Calls
// ---------------------------------------------------------------------------

export interface LegInfo {
  leg_id: string
  state: string
  direction?: string
  domain?: string
  device_number?: string
  user_id?: number
  username?: string
  leg_role?: string
  trunk_name?: string
  gateway_name?: string
  queue_attempt_id?: string
  queue_name?: string
  recording_id?: string
  primary?: boolean
  held?: boolean
  force_closed?: boolean
  started_at: string
  answered_at?: string
  bridged_at?: string
  hangup_at?: string
  destroyed_at?: string
  hangup_cause?: string
}

export interface CallInfo {
  call_id: string
  node: string
  state: string
  caller: string
  callee: string
  domain: string
  direction: string
  leg_count: number
  active_leg_count: number
  legs?: LegInfo[]
  started_at: string
  answered_at?: string
  hangup_at?: string
  hangup_cause?: string
  end_reason?: string
}

export interface CallListResponse {
  items: CallInfo[]
  total: number
  limit: number
  offset: number
}

export interface CallListQuery {
  node?: string
  device_number?: string
  user_id?: number
  limit?: number
  offset?: number
}

export interface OriginateRequest {
  node?: string
  endpoint: string
  device_number?: string
  leg_role?: string
  caller_id_number?: string
  timeout_seconds?: number
  vars?: Record<string, string>
}

export interface OriginateResponse {
  result: string
  domain: string
  node: string
  call_id: string
  job_id: string
}

export interface CallControlResponse {
  result: string
  call_id?: string
  node?: string
  device_number?: string
  user_id?: number
  domain?: string
  connect_id?: string
}

export interface TransferRequest {
  target: string
  target_domain?: string
  context?: string
  transfer_mode?: 'device' | 'dialplan'
  leg_preference?: 'a' | 'b' | 'both'
}

// ---------------------------------------------------------------------------
// Monitors
// ---------------------------------------------------------------------------

export type MonitorMode = 'listen' | 'whisper' | 'barge'
export type WhisperSide = 'target' | 'peer'

export interface MonitorState {
  id: string
  domain: string
  node: string
  supervisor_device_number: string
  supervisor_leg_id?: string
  target_call_id: string
  target_device_number?: string
  target_leg_id: string
  mode: MonitorMode | string
  whisper_side?: WhisperSide | string
  dtmf_control: boolean
  state: string
  job_id?: string
  requested_at: string
  answered_at?: string
  ended_at?: string
  end_reason?: string
  error?: string
}

export interface MonitorsResponse {
  monitors: MonitorState[]
}

export interface CreateMonitorRequest {
  supervisor_device_number?: string
  target_device_number?: string
  target_call_id?: string
  node?: string
  mode?: MonitorMode
  whisper_side?: WhisperSide
  dtmf_control?: boolean
  timeout_seconds?: number
}

export interface MonitorCreateResponse {
  result: string
  monitor: MonitorState
}

export interface MonitorModeRequest {
  mode: MonitorMode
  whisper_side?: WhisperSide
}

export interface MonitorModeResponse {
  result: string
  monitor_id: string
  mode: MonitorMode | string
  whisper_side?: WhisperSide | string
  monitor?: MonitorState
}

export interface MonitorStopResponse {
  result: string
  monitor_id: string
}

// ---------------------------------------------------------------------------
// Realtime event payloads
// ---------------------------------------------------------------------------

export interface CallAssignedEvent {
  call_id: string
  node?: string
  queue_name: string
  queue_attempt_id?: string
  connect_id?: string
  user_id: number
  device_number?: string
  caller?: string
  callee?: string
  direction?: string
  offered_at: string
  attempt: number
}

export interface CallAnsweredEvent {
  call_id: string
  node?: string
  queue_name?: string
  queue_attempt_id?: string
  user_id: number
  device_number?: string
  leg_id?: string
  caller?: string
  callee?: string
  direction?: string
  answered_at: string
}

export interface CallHungupEvent {
  call_id: string
  node?: string
  queue_name?: string
  queue_attempt_id?: string
  user_id: number
  device_number?: string
  leg_id?: string
  caller?: string
  callee?: string
  direction?: string
  assigned_at?: string
  answered_at?: string
  hangup_at?: string
  talk_seconds: number
  answered: boolean
  end_reason?: string
  hangup_cause?: string
}

export interface QueueWaitingCall {
  call_id: string
  node?: string
  queue_attempt_id?: string
  queue_name: string
  caller?: string
  callee?: string
  direction?: string
  enqueued_at: string
  max_wait_seconds: number
}
