import { ApiError } from '@/apis/request'

const FRIENDLY_MESSAGES: Record<string, string> = {
  AGENT_BUSY: '坐席正在振铃或通话，无法执行该操作',
  AGENT_NOT_FOUND: '坐席尚未登录或不存在',
  AGENT_NOT_LOGGED_IN: '该分机当前没有已登录坐席',
  AGENT_DISABLED: '该账号未启用 ACD 坐席',
  DEVICE_BUSY: '分机当前正在通话或已被占用',
  EXTENSION_BUSY: '分机当前正在通话或已被占用',
  DEVICE_IN_USE: '该分机已被其他坐席占用',
  USER_BUSY: '该坐席当前正在通话或振铃',
  SUPERVISOR_BUSY: '班长分机正在通话中',
  SUPERVISOR_DISABLED: '班长分机不可用',
  SUPERVISOR_NOT_FOUND: '班长分机不存在',
  SUPERVISOR_IS_TARGET: '班长分机不能监听自己',
  TARGET_NOT_ACTIVE: '目标分机当前没有活跃通话',
  TARGET_NOT_FOUND: '目标分机或通话不存在',
  TARGET_AMBIGUOUS: '目标通话在多个节点存在，请指定节点',
  NODE_AMBIGUOUS: '存在多个节点，请明确指定节点',
  NODE_UNAVAILABLE: 'FreeSWITCH 节点不可用',
  CALL_NOT_FOUND: '通话不存在或已结束',
  CALL_NOT_ACTIVE: '通话当前没有可控制的活跃 leg',
  CALL_AMBIGUOUS: '通话 ID 在多个节点存在，请指定节点',
  CALL_NOT_MONITORABLE: '只有已桥接且未保持的通话可以监听',
  MONITOR_ALREADY_ACTIVE: '该通话已有监听会话',
  MONITOR_NOT_ACTIVE: '监听会话已结束或正在结束',
  MONITOR_NOT_FOUND: '监听会话不存在',
  MONITOR_DTMF_DISABLED: '该监听会话未开启 DTMF 控制，无法切换模式',
  MONITOR_UNAVAILABLE: '监听服务不可用',
  CROSS_NODE_MONITOR_UNSUPPORTED: '班长与目标不在同一节点，暂不支持跨节点监听',
  CROSS_NODE_TRANSFER_UNSUPPORTED: '目标分机不在当前节点，暂不支持跨节点转接',
  CROSS_DOMAIN_FORBIDDEN: '当前版本禁止跨 domain 转接',
  CONNECT_BUSY: '该通话已有进行中的转接，请稍后再试',
  CONNECT_UNAVAILABLE: '转接服务不可用',
  ESL_UNAVAILABLE: 'FreeSWITCH 节点不可用',
  ESL_ERROR: 'FreeSWITCH 命令执行失败',
  DOMAIN_NOT_CONFIGURED: '当前 domain 没有可用的 FreeSWITCH 节点',
  INVALID_ARGUMENT: '请求参数不合法',
  FORBIDDEN: '当前账号无权执行该操作',
  CONFIG_REVISION_CONFLICT: '配置已被其他人修改，请加载最新数据后重试',
  CONFIG_VERSION_CONFLICT: '配置已被其他人修改，请加载最新数据后重试',
  USER_REVISION_CONFLICT: '用户信息已被其他人修改，请加载最新数据后重试',
  CONFIG_APPLIED_RELOAD_PENDING: '配置已保存，正在后台生效，请勿重复提交',
  VERSION_REQUIRED: '缺少配置版本号，请刷新后重试',
  USER_NOT_FOUND: '用户不存在',
  USER_EXISTS: '用户名已存在',
  PRIMARY_DEVICE_IN_USE: '该分机已绑定其他账号',
  LAST_ADMIN: '不能删除或禁用最后一个启用的管理员',
  DEVICE_NOT_FOUND: '设备不存在',
  DEVICE_EXISTS: '分机号已存在',
  INBOUND_ROUTE_NOT_FOUND: '呼入路由不存在',
  INBOUND_ROUTE_EXISTS: '呼入路由已存在',
  OUTBOUND_ROUTE_NOT_FOUND: '呼出路由不存在',
  OUTBOUND_ROUTE_EXISTS: '呼出路由已存在',
  TRUNK_NOT_FOUND: 'Trunk 不存在',
  TRUNK_EXISTS: 'Trunk 名称已存在',
  TRUNK_IN_USE: '仍有呼出路由引用该 Trunk，无法删除',
  DIRECTORY_USER_EXISTS: '注册用户名与现有设备分机号冲突',
  FLOW_NOT_FOUND: '流程或版本不存在',
  FLOW_EXISTS: '流程 ID 已存在',
  FLOW_INVALID: '流程校验失败，请检查节点与连线',
  FLOW_RUN_NOT_FOUND: '流程运行记录不存在',
  CDR_NOT_FOUND: '通话记录不存在',
  CDR_AMBIGUOUS: '通话 ID 存在于多个节点，请指定节点',
  AUDIT_UNAVAILABLE: '审计日志存储不可用',
  INVALID_CREDENTIALS: '用户名或密码错误，或账号已禁用',
  UNAUTHORIZED: '登录状态已失效，请重新登录',
  RATE_LIMITED: '操作过于频繁，请稍后再试',
  NETWORK_ERROR: '网络异常或服务不可达，请检查连接后重试',
}

export function describeError(error: unknown, fallback = '操作失败，请稍后重试'): string {
  if (error instanceof ApiError) {
    const mapped = FRIENDLY_MESSAGES[error.code]
    if (mapped) return mapped
    if (error.status === 403) return FRIENDLY_MESSAGES.FORBIDDEN
    if (error.message) return error.message
    return fallback
  }
  if (error instanceof Error && error.message) return error.message
  return fallback
}
