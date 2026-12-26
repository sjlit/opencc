
export interface ApiEnvelope<T> {
  code: string
  message: string
  data: T
  request_id?: string
}

export interface PageQuery {
  limit?: number
  offset?: number
}

export interface TimeWindowMeta {
  from: string
  to: string
}

export interface QueryPolicy {
  default_preset: string
  default_span_seconds: number
  max_span_seconds: number
  max_lookback_seconds: number
  presets: string[]
}

export interface QueryPoliciesResponse {
  policies: Record<string, QueryPolicy>
  timezone?: string
  utc_offset_seconds?: number
  server_now?: string
}

export interface PageResult<T> {
  items: T[]
  total: number
  limit: number
  offset: number
  window?: TimeWindowMeta
}

export interface OptionItem {
  value: string | number
  label: string
  enabled?: boolean
}

export interface OptionQueryBase {
  limit?: number
}

export interface TrunkOptionItem {
  value: string
  label: string
  enabled: boolean
}

export interface OptionResult<T = OptionItem> {
  items: T[]
  total: number
  limit: number
  offset?: number
}

export interface RoleRef {
  id: number
  code: string
  name: string
}

export interface DepartmentRef {
  id: number
  name: string
}

export interface UserOptionItem {
  value: number
  label: string
  enabled: boolean
  acd_enabled: boolean
  role_id: number
  role: RoleRef
  department_id?: number
  department?: DepartmentRef
  username: string
  display_name?: string
}

export interface DeviceOptionItem {
  value: string
  label: string
  enabled: boolean
  number: string
  display_name?: string
}

export interface QueueMemberBrief {
  user_id: number
  penalty?: number
  enabled: boolean
}

export interface QueueOptionItem {
  value: string
  label: string
  enabled: boolean
  name: string
  strategy: string
  members?: QueueMemberBrief[]
}

export interface FlowOptionItem {
  value: string
  label: string
  enabled: boolean
  flow_id: string
  name: string
}

export interface FlowVersionOptionItem {
  value: number
  label: string
  enabled: boolean
  version: number
  active: boolean
}
export interface User {
  id: number
  domain: string
  username: string
  display_name?: string
  role_id: number
  role: RoleRef
  department_id?: number
  department?: DepartmentRef
  permissions?: string[]
  primary_device_number?: string
  acd_enabled?: boolean
  enabled: boolean
  revision: number
  last_login_at?: string
  created_at: string
  updated_at: string
}

export interface UsersResponse {
  users: User[]
}

export interface CreateUserRequest {
  username: string
  password: string
  display_name?: string
  role_id: number
  department_id?: number | null
  primary_device_number?: string
  acd_enabled?: boolean
  enabled?: boolean
}

export interface UpdateUserRequest {
  display_name?: string
  password?: string
  role_id?: number
  department_id?: number | null
  primary_device_number?: string
  acd_enabled?: boolean
  enabled?: boolean
  revision: number
}

export interface Role {
  id: number
  domain: string
  code: string
  name: string
  description: string
  revision: number
  permissions?: string[]
  user_count: number
  created_at: string
  updated_at: string
}

export interface RoleOptionItem {
  value: number
  label: string
  enabled: boolean
  id: number
  code: string
  name: string
  description: string
}

export interface CreateRoleRequest {
  code: string
  name: string
  description?: string
  permissions: string[]
}

export interface UpdateRoleRequest extends CreateRoleRequest {
  revision: number
}

export interface Department {
  id: number
  domain: string
  parent_id?: number
  name: string
  path: string
  sort: number
  revision: number
  user_count: number
  created_at: string
  updated_at: string
}

export interface DepartmentOptionItem {
  value: number
  label: string
  enabled: boolean
  id: number
  parent_id?: number
  name: string
  path: string
}

export interface CreateDepartmentRequest {
  parent_id?: number | null
  name: string
  sort: number
}

export interface UpdateDepartmentRequest {
  parent_id?: number | null
  name: string
  sort: number
  revision: number
}

export interface TokenResponse {
  access_token: string
  token_type: string
  expires_in: number
  refresh_token: string
  refresh_expires_in: number
  user: User
}

export interface ConsoleTokenResponse {
  access_token: string
  token_type: string
  expires_in: number
  refresh_expires_in?: number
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

export interface RetentionStatusItem {
  target: string
  configured: boolean
  retention_seconds: number
  interval_seconds: number
  last_run_at?: string
  last_success_at?: string
  last_error?: string
  last_deleted_rows: number
  last_deleted_files: number
  total_deleted_rows: number
  total_deleted_files: number
}

export interface RetentionStatusResponse {
  targets: RetentionStatusItem[]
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
  state?: string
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
  routing_generation: number
  queues_applied_generation: number
  gateways_applied_generation: number
  pending: boolean
  loaded_at?: string
  last_attempt_at?: string
  last_success_at?: string
  last_error: string
  consecutive_failures: number
  device_count: number
  inbound_route_count: number
  trunk_count: number
  outbound_route_count: number
  queue_count: number
}

export interface ConfigReloadResponse {
  result: string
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
  /** Screen-pop context: who is calling and how long they waited. */
  caller?: string
  callee?: string
  direction?: string
  enqueued_at?: string
  wait_seconds?: number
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
  /** Call the running wrap-up belongs to; empty once the wrap-up ends. */
  wrap_up_call_id?: string
  wrap_up_queue_name?: string
  /** Most recent connected call; stays until the next call ends. */
  last_call_id?: string
  last_call_node?: string
  last_queue_name?: string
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
  /** Either side of the bridge is on hold / the device's own leg is muted. */
  held?: boolean
  muted?: boolean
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

export interface CreateDeviceRequest {
  number: string
  display_name?: string
  password: string
  call_timeout: number
  user_context: string
  caller_id_name?: string
  caller_id_number?: string
  enabled?: boolean
}

export interface UpdateDeviceRequest {
  display_name?: string
  password?: string
  call_timeout: number
  user_context: string
  caller_id_name?: string
  caller_id_number?: string
  enabled?: boolean
  revision: number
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
  disposition_required?: boolean
  enabled: boolean
  revision: number
  members?: QueueMember[]
}

export interface QueuesResponse {
  queues: QueueDefinition[]
}

export interface QueueWriteRequest {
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
  disposition_required?: boolean
  enabled: boolean
  members?: QueueMember[]
  revision?: number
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
  muted?: boolean
  bridged_to_leg_id?: string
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
  leg_id?: string
  device_number?: string
  user_id?: number
  domain?: string
  connect_id?: string
  source_leg_id?: string
  anchor_leg_id?: string
  replace_leg_id?: string
  target_leg_id?: string
}

export interface TransferRequest {
  target: string
  target_domain?: string
  context?: string
  transfer_mode: 'device' | 'dialplan'
  source_leg_id: string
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

export interface QueueWaitingResponse {
  waiting: QueueWaitingCall[]
}

// ---------------------------------------------------------------------------
// Trunks
// ---------------------------------------------------------------------------

export type TrunkMode = 'peer' | 'register' | 'remote_register'

export interface Trunk {
  domain: string
  name: string
  trunk_mode: TrunkMode | string
  profile: string
  gateway_name?: string
  proxy?: string
  transport: string
  username?: string
  password_set: boolean
  from_domain?: string
  from_user?: string
  register_user?: string
  register_password_set: boolean
  caller_id_name?: string
  caller_id_number?: string
  expire_seconds: number
  retry_seconds: number
  codec_prefs?: string
  enabled: boolean
  revision: number
  created_at?: string
  updated_at?: string
}

export interface TrunksResponse {
  trunks: Trunk[]
}

export interface TrunkWriteRequest {
  name: string
  trunk_mode: string
  profile?: string
  gateway_name?: string
  proxy?: string
  transport?: string
  username?: string
  password?: string
  from_domain?: string
  from_user?: string
  register_user?: string
  register_password?: string
  caller_id_name?: string
  caller_id_number?: string
  expire_seconds?: number
  retry_seconds?: number
  codec_prefs?: string
  enabled?: boolean
  revision?: number
}

export interface TrunkState {
  domain: string
  name: string
  trunk_mode: string
  enabled: boolean
  register_user?: string
  registered?: boolean
  registration?: DeviceRegistration
  gateway_name?: string
  node?: string
  gateway_status?: string
  error?: string
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

export interface InboundRoute {
  domain: string
  destination: string
  flow_id: string
  flow_version: number
  enabled: boolean
  revision: number
  created_at?: string
  updated_at?: string
}

export interface InboundRoutesResponse {
  routes: InboundRoute[]
}

export interface InboundRouteWriteRequest {
  destination: string
  flow_id: string
  flow_version: number
  enabled?: boolean
  revision?: number
}

export interface OutboundRoute {
  domain: string
  name: string
  priority: number
  match_prefix: string
  strip_digits: number
  prepend?: string
  trunk_name: string
  caller_id_mode: string
  caller_id_number?: string
  enabled: boolean
  revision: number
  created_at?: string
  updated_at?: string
}

export interface OutboundRoutesResponse {
  routes: OutboundRoute[]
}

export interface OutboundRouteWriteRequest {
  name: string
  priority: number
  match_prefix: string
  strip_digits: number
  prepend?: string
  trunk_name: string
  caller_id_mode: string
  caller_id_number?: string
  enabled?: boolean
  revision?: number
}

// ---------------------------------------------------------------------------
// Flows
// ---------------------------------------------------------------------------

export interface FlowIssue {
  node_id?: string
  field?: string
  transition_result?: string
  code: string
  message: string
}

export interface FlowVariableDef {
  name: string
  type?: string
  default?: unknown
}

export interface FlowExportDef {
  variable: string
  name: string
}

export interface FlowTransition {
  result: string
  next: string
}

export interface FlowNodeDef {
  id: string
  title?: string
  runnable: string
  arguments?: Record<string, unknown>
  transitions?: FlowTransition[]
}

export interface FlowNodePosition {
  x: number
  y: number
}

export interface FlowLayout {
  nodes?: Record<string, FlowNodePosition>
}

export interface FlowFieldInfo {
  name: string
  type: string
  required?: boolean
  min?: number
  max?: number
  enum?: string[]
  pattern?: string
  template?: boolean
  ref?: boolean
  default?: unknown
}

export interface FlowOutcomeInfo {
  value: string
  failure: boolean
}

export interface FlowKindInfo {
  name: string
  ends_run: boolean
  takes_input: boolean
  outcomes: FlowOutcomeInfo[]
  fields: FlowFieldInfo[]
}

export interface FlowKindsLimits {
  max_nodes: number
  max_exports: number
  node_id_pattern: string
  call_attributes: string[]
}

export interface FlowKindsResponse {
  limits: FlowKindsLimits
  kinds: FlowKindInfo[]
}

export interface FlowDefinition {
  id: string
  domain?: string
  name: string
  version?: number
  start: string
  fallback?: string
  variables?: FlowVariableDef[]
  exports?: FlowExportDef[]
  nodes: FlowNodeDef[]
  layout?: FlowLayout
}

export interface FlowWriteRequest {
  flow_id?: string
  name?: string
  start: string
  fallback?: string
  variables?: FlowVariableDef[]
  exports?: FlowExportDef[]
  nodes: FlowNodeDef[]
  layout?: FlowLayout
}

export interface FlowSummary {
  flow_id: string
  name: string
  latest_version: number
  active_version: number
  updated_at?: string
}

export interface FlowsResponse {
  flows: FlowSummary[]
}

export interface FlowVersionInfo {
  domain: string
  flow_id: string
  name: string
  version: number
  active: boolean
  created_at?: string
  updated_at?: string
}

export interface FlowVersionsResponse {
  flow_id: string
  versions: FlowVersionInfo[]
  total: number
  limit: number
  offset: number
}

export interface FlowVersion {
  domain: string
  flow_id: string
  name: string
  version: number
  active: boolean
  definition: FlowDefinition
  warnings?: FlowIssue[]
  created_at?: string
  updated_at?: string
}

export interface FlowValidateResponse {
  flow_id: string
  valid: boolean
  errors: FlowIssue[]
  warnings: FlowIssue[]
}

// ---------------------------------------------------------------------------
// CDR
// ---------------------------------------------------------------------------

export interface CDRCall {
  node: string
  call_id: string
  domain: string
  direction?: string
  caller?: string
  callee?: string
  caller_device_number?: string
  last_agent_user_id?: number
  last_agent_username?: string
  last_agent_device_number?: string
  last_queue_name?: string
  state: string
  end_reason?: string
  started_at?: string
  answered_at?: string
  first_agent_answered_at?: string
  hangup_at?: string
  bill_seconds: number
  agent_talk_seconds: number
  queue_wait_seconds: number
  transfer_count: number
  hangup_cause?: string
  /** Wrap-up outcome the agent filed for this call, if any. */
  disposition?: CDRDisposition
  created_at?: string
  updated_at?: string
}

export interface CDRDisposition {
  user_id: number
  queue_name?: string
  code?: string
  label?: string
  note?: string
  created_at?: string
  updated_at?: string
}

// ---------------------------------------------------------------------------
// Dispositions (agent wrap-up outcome codes)
// ---------------------------------------------------------------------------

export interface DispositionCode {
  id: number
  domain?: string
  /** Empty means the code is available to every queue of the domain. */
  queue_name?: string
  code: string
  label: string
  require_note: boolean
  enabled: boolean
  sort: number
  revision: number
  created_at?: string
  updated_at?: string
}

export interface DispositionCodesResponse {
  items: DispositionCode[]
  total: number
}

export interface DispositionCodeWriteRequest {
  queue_name?: string
  code: string
  label: string
  require_note?: boolean
  enabled?: boolean
  sort?: number
  revision?: number
}

// ---------------------------------------------------------------------------
// Agent workbench (self-service)
// ---------------------------------------------------------------------------

export interface DeviceInfo {
  domain?: string
  number: string
  state: string
  registration?: DeviceRegistration
  current_user?: DeviceUser
  call?: DeviceCall
}

export interface WrapUpRequest {
  code?: string
  note?: string
  /** Ends the wrap-up after recording; defaults to true. */
  finish?: boolean
}

export interface CDRLeg {
  node: string
  call_id: string
  leg_id: string
  domain?: string
  device_number?: string
  user_id?: number
  leg_role?: string
  trunk_name?: string
  gateway_name?: string
  direction?: string
  state: string
  queue_attempt_id?: string
  queue_name?: string
  recording_id?: string
  primary?: boolean
  started_at?: string
  answered_at?: string
  bridged_at?: string
  hangup_at?: string
  bill_seconds: number
  hangup_cause?: string
}

export interface CDRQueueAttempt {
  id: string
  domain: string
  node: string
  call_id: string
  queue_name: string
  enqueued_at?: string
  dequeued_at?: string
  wait_seconds: number
  max_wait_seconds: number
  service_level_target_seconds: number
  result: string
  answered_leg_id?: string
  answered_device_number?: string
  answered_user_id?: number
  finished: boolean
  created_at?: string
  updated_at?: string
}

export interface CDRFlow {
  node: string
  run_id?: string
  flow_id?: string
  flow_version?: number
  flow_node_id: string
  title?: string
  runnable?: string
  arguments?: unknown
  result?: string
  error?: string
  started_at?: string
  ended_at?: string
}

export interface CDRCallDetail {
  call: CDRCall
  legs: CDRLeg[]
  queue_attempts: CDRQueueAttempt[]
  flows: CDRFlow[]
}

export interface CDRCallListQuery {
  node?: string
  caller?: string
  callee?: string
  caller_device_number?: string
  last_agent_device_number?: string
  last_agent_user_id?: number
  state?: string
  end_reason?: string
  direction?: string
  disposition_code?: string
  from?: string
  to?: string
  limit?: number
  offset?: number
}

export interface CDRCallListResponse {
  items: CDRCall[]
  total: number
  limit: number
  offset: number
  window?: TimeWindowMeta
}

export interface CDRQueueAttemptQuery {
  node?: string
  queue_name?: string
  result?: string
  device_number?: string
  user_id?: number
  from?: string
  to?: string
  limit?: number
  offset?: number
}

export interface CDRQueueAttemptListResponse {
  items: CDRQueueAttempt[]
  total: number
  limit: number
  offset: number
  window?: TimeWindowMeta
}

// ---------------------------------------------------------------------------
// Flow runs
// ---------------------------------------------------------------------------

export interface FlowRun {
  id: string
  domain: string
  node: string
  call_id: string
  leg_id: string
  flow_id: string
  flow_version: number
  status: string
  current_node: string
  end_reason?: string
  duration_ms?: number
  started_at: string
  updated_at?: string
  ended_at?: string
}

export interface FlowRunStep {
  id: string
  run_id: string
  seq: number
  node_id: string
  title?: string
  runnable: string
  arguments?: string
  result: string
  error?: string
  started_at: string
  ended_at: string
}

export interface FlowRunDetail {
  run: FlowRun
  steps: FlowRunStep[]
}

export interface FlowRunStats {
  flow_id: string
  flow_version: number
  status: string
  count: number
  avg_duration_ms: number
  max_duration_ms: number
}

export interface FlowRunListQuery {
  call_id?: string
  flow_id?: string
  status?: string
  from?: string
  to?: string
  limit?: number
  offset?: number
}

export interface FlowRunStatsQuery {
  flow_id?: string
  status?: string
  from?: string
  to?: string
}

// ---------------------------------------------------------------------------
// Audit logs
// ---------------------------------------------------------------------------

export interface AuditLog {
  id: number
  request_id: string
  user_id: number
  username: string
  domain: string
  method: string
  path: string
  status: number
  remote_addr: string
  user_agent: string
  duration_ms: number
  created_at: string
}

export interface AuditLogQuery {
  from?: string
  to?: string
  username?: string
  method?: string
  path?: string
  limit?: number
  offset?: number
}

export interface AuditLogsResponse {
  items: AuditLog[]
  total: number
  limit: number
  offset: number
  window?: TimeWindowMeta
}

// ---------------------------------------------------------------------------
// Route calendars and caller lists
// ---------------------------------------------------------------------------

export interface CalendarWeeklyRule {
  weekday: number
  start: string
  end: string
}

export interface CalendarRange {
  start: string
  end: string
}

export interface CalendarException {
  date?: string
  start_date?: string
  end_date?: string
  closed: boolean
  ranges?: CalendarRange[]
}

export interface CalendarRules {
  weekly: CalendarWeeklyRule[]
  exceptions?: CalendarException[]
}

export interface CalendarItem {
  id: number
  domain?: string
  name: string
  display_name: string
  rules: CalendarRules
  enabled: boolean
  revision: number
  created_at?: string
  updated_at?: string
}

export interface CalendarWriteRequest {
  name?: string
  display_name: string
  rules: CalendarRules
  enabled?: boolean
  revision?: number
}

export interface CallerList {
  id: number
  domain?: string
  name: string
  kind: string
  description: string
  enabled: boolean
  revision: number
  entry_count: number
  created_at?: string
  updated_at?: string
}

export interface CallerListWriteRequest {
  name?: string
  kind: string
  description: string
  enabled?: boolean
  revision?: number
  entries?: CallerEntry[]
}

export interface CallerEntry {
  number: string
  note?: string
}

export interface CallerListEntriesResponse {
  items: CallerEntry[]
  total: number
  limit: number
  offset: number
}

// ---------------------------------------------------------------------------
// Consult transfer (agent workbench)
// ---------------------------------------------------------------------------

export interface ConsultView {
  domain?: string
  user_id?: number
  device_number?: string
  call_id: string
  node: string
  agent_leg_id?: string
  customer_leg_id?: string
  target_device_number: string
  target_leg_id?: string
  connect_id?: string
  state: string
  started_at?: string
  last_error?: string
}

export interface ConsultResponse {
  result?: string
  consult: ConsultView | null
}
