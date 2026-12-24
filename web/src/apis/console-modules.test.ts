import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('./request', () => ({
  http: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

import { http } from './request'
import { listAuditLogs } from './audit'
import { getCDRCall, listCDRCalls, listCDRQueueAttempts } from './cdr'
import { createDevice, deleteDevice, updateDevice } from './devices'
import { getFlowRunStats, listFlowRuns } from './flowRuns'
import {
  createFlowVersion,
  getFlowVersion,
  listFlowVersions,
  publishFlowVersion,
  rollbackFlowVersion,
  validateFlow,
} from './flows'
import { createQueue, deleteQueue, replaceQueueMembers, updateQueue } from './queues'
import {
  createInboundRoute,
  createOutboundRoute,
  deleteInboundRoute,
  deleteOutboundRoute,
  updateInboundRoute,
  updateOutboundRoute,
} from './routes'
import { createTrunk, deleteTrunk, getTrunkState, updateTrunk } from './trunks'
import { createUser, deleteUser, updateUser } from './users'

const getMock = http.get as unknown as ReturnType<typeof vi.fn>
const postMock = http.post as unknown as ReturnType<typeof vi.fn>
const putMock = http.put as unknown as ReturnType<typeof vi.fn>
const deleteMock = http.delete as unknown as ReturnType<typeof vi.fn>

describe('phase 2 API modules', () => {
  beforeEach(() => {
    getMock.mockReset()
    postMock.mockReset()
    putMock.mockReset()
    deleteMock.mockReset()
  })

  it('serializes CDR filters, pagination and detail node', async () => {
    getMock.mockResolvedValueOnce({ total: 3, limit: 50, offset: 100 })
    const page = await listCDRCalls({
      node: ' fs1 ',
      caller: ' 1001 ',
      callee: '',
      state: 'ended',
      from: '2026-12-21T00:00:00Z',
      to: '',
      limit: 50,
      offset: 100,
    })
    expect(getMock).toHaveBeenCalledWith('/cdr/calls', {
      params: {
        node: 'fs1',
        caller: '1001',
        state: 'ended',
        from: '2026-12-21T00:00:00Z',
        limit: 50,
        offset: 100,
      },
    })
    expect(page).toEqual({ items: [], total: 3, limit: 50, offset: 100 })

    getMock.mockResolvedValueOnce({ call: { call_id: 'a/b' } })
    await getCDRCall('a/b', ' fs1 ')
    expect(getMock).toHaveBeenLastCalledWith('/cdr/calls/a%2Fb', {
      params: { node: 'fs1' },
    })

    getMock.mockResolvedValueOnce({})
    await listCDRQueueAttempts({ queue_name: ' support ', result: 'timeout', user_id: 0 })
    expect(getMock).toHaveBeenLastCalledWith('/cdr/queue-attempts', {
      params: { queue_name: 'support', result: 'timeout' },
    })
  })

  it('sends user create/update/delete payloads and revisions', async () => {
    postMock.mockResolvedValueOnce({ id: 1 })
    await createUser({ username: 'alice', password: 'secret123', role_id: 2, department_id: 3 })
    expect(postMock).toHaveBeenCalledWith('/users', {
      username: 'alice',
      password: 'secret123',
      role_id: 2,
      department_id: 3,
    })

    putMock.mockResolvedValueOnce({ id: 1 })
    await updateUser(1, { display_name: 'Alice', revision: 4 })
    expect(putMock).toHaveBeenCalledWith('/users/1', { display_name: 'Alice', revision: 4 })

    deleteMock.mockResolvedValueOnce(undefined)
    await deleteUser(1)
    expect(deleteMock).toHaveBeenCalledWith('/users/1')
  })

  it('sends device and queue writes with encoded names and revisions', async () => {
    postMock.mockResolvedValueOnce({ number: '1001' })
    await createDevice({
      number: '1001',
      password: 'pwd',
      call_timeout: 30,
      user_context: 'default',
    })
    expect(postMock).toHaveBeenCalledWith('/devices', {
      number: '1001',
      password: 'pwd',
      call_timeout: 30,
      user_context: 'default',
    })

    putMock.mockResolvedValueOnce({})
    await updateDevice('1001', { call_timeout: 30, user_context: 'default', enabled: false, revision: 2 })
    expect(putMock).toHaveBeenCalledWith('/devices/1001', {
      call_timeout: 30,
      user_context: 'default',
      enabled: false,
      revision: 2,
    })

    deleteMock.mockResolvedValueOnce(undefined)
    await deleteDevice('1001')
    expect(deleteMock).toHaveBeenCalledWith('/devices/1001')

    postMock.mockResolvedValueOnce({})
    await createQueue({ name: 'support', strategy: 'round_robin' } as never)
    expect(postMock).toHaveBeenCalledWith('/queues', { name: 'support', strategy: 'round_robin' })

    putMock.mockResolvedValueOnce({})
    await updateQueue('support', { name: 'support', revision: 3 } as never)
    expect(putMock).toHaveBeenCalledWith('/queues/support', { name: 'support', revision: 3 })

    putMock.mockResolvedValueOnce(undefined)
    await replaceQueueMembers('support', {
      name: 'support',
      revision: 4,
      members: [{ user_id: 1, penalty: 0, enabled: true }],
    } as never)
    expect(putMock).toHaveBeenCalledWith('/queues/support/members', {
      members: [{ user_id: 1, penalty: 0, enabled: true }],
      revision: 4,
    })

    deleteMock.mockResolvedValueOnce(undefined)
    await deleteQueue('support')
    expect(deleteMock).toHaveBeenCalledWith('/queues/support')
  })

  it('handles trunk writes and state lookup', async () => {
    postMock.mockResolvedValueOnce({})
    await createTrunk({ name: 'gw1', trunk_mode: 'peer', proxy: '1.2.3.4:5060' })
    expect(postMock).toHaveBeenCalledWith('/trunks', {
      name: 'gw1',
      trunk_mode: 'peer',
      proxy: '1.2.3.4:5060',
    })

    putMock.mockResolvedValueOnce({})
    await updateTrunk('gw/1', { name: 'gw/1', trunk_mode: 'peer', proxy: '1.2.3.4', revision: 5 })
    expect(putMock).toHaveBeenCalledWith('/trunks/gw%2F1', {
      name: 'gw/1',
      trunk_mode: 'peer',
      proxy: '1.2.3.4',
      revision: 5,
    })

    getMock.mockResolvedValueOnce({ name: 'gw1' })
    await getTrunkState('gw1')
    expect(getMock).toHaveBeenCalledWith('/trunks/gw1/state')

    deleteMock.mockResolvedValueOnce(undefined)
    await deleteTrunk('gw1')
    expect(deleteMock).toHaveBeenCalledWith('/trunks/gw1')
  })

  it('handles inbound and outbound route CRUD', async () => {
    postMock.mockResolvedValueOnce({})
    await createInboundRoute({ destination: '400', flow_id: 'main', flow_version: 0, enabled: true })
    expect(postMock).toHaveBeenCalledWith('/inbound-routes', {
      destination: '400',
      flow_id: 'main',
      flow_version: 0,
      enabled: true,
    })

    putMock.mockResolvedValueOnce({})
    await updateInboundRoute('400 800', {
      destination: '400 800',
      flow_id: 'main',
      flow_version: 2,
      revision: 1,
    })
    expect(putMock).toHaveBeenCalledWith('/inbound-routes/400%20800', {
      destination: '400 800',
      flow_id: 'main',
      flow_version: 2,
      revision: 1,
    })

    deleteMock.mockResolvedValueOnce(undefined)
    await deleteInboundRoute('+8613800000000')
    expect(deleteMock).toHaveBeenCalledWith('/inbound-routes/%2B8613800000000')

    postMock.mockResolvedValueOnce({})
    await createOutboundRoute({
      name: 'mobile',
      priority: 10,
      match_prefix: '9',
      strip_digits: 1,
      trunk_name: 'gw1',
      caller_id_mode: 'trunk',
    })
    expect(postMock).toHaveBeenCalledWith('/outbound-routes', expect.objectContaining({ name: 'mobile' }))

    putMock.mockResolvedValueOnce({})
    await updateOutboundRoute('mobile', {
      name: 'mobile',
      priority: 20,
      match_prefix: '9',
      strip_digits: 1,
      trunk_name: 'gw1',
      caller_id_mode: 'custom',
      caller_id_number: '400',
      revision: 2,
    })
    expect(putMock).toHaveBeenCalledWith('/outbound-routes/mobile', expect.objectContaining({ revision: 2 }))

    deleteMock.mockResolvedValueOnce(undefined)
    await deleteOutboundRoute('mobile')
    expect(deleteMock).toHaveBeenCalledWith('/outbound-routes/mobile')
  })

  it('handles flow versions, validation, publish and rollback', async () => {
    getMock.mockResolvedValueOnce({ items: [], total: 0, limit: 20, offset: 0 })
    await listFlowVersions('main')
    expect(getMock).toHaveBeenCalledWith('/flows/main/versions')

    getMock.mockResolvedValueOnce({ flow_id: 'main', version: 2 })
    await getFlowVersion('main', 2)
    expect(getMock).toHaveBeenCalledWith('/flows/main/versions/2')

    postMock.mockResolvedValueOnce({ flow_id: 'main', version: 3 })
    await createFlowVersion('main', {
      flow_id: 'main',
      start: 'hangup',
      nodes: [{ id: 'hangup', runnable: 'hangup' }],
    })
    expect(postMock).toHaveBeenCalledWith('/flows/main/versions', {
      flow_id: 'main',
      start: 'hangup',
      nodes: [{ id: 'hangup', runnable: 'hangup' }],
    })

    postMock.mockResolvedValueOnce({})
    await publishFlowVersion('main', 3)
    expect(postMock).toHaveBeenCalledWith('/flows/main/publish', { version: 3 })

    postMock.mockResolvedValueOnce({})
    await rollbackFlowVersion('main', 1)
    expect(postMock).toHaveBeenCalledWith('/flows/main/rollback', { version: 1 })

    postMock.mockResolvedValueOnce({ valid: true, errors: [], warnings: [] })
    await validateFlow('main', { start: 'hangup', nodes: [] })
    expect(postMock).toHaveBeenLastCalledWith(
      '/flows/main/validate',
      { start: 'hangup', nodes: [] },
      { params: undefined },
    )

    postMock.mockResolvedValueOnce({ valid: true, errors: [], warnings: [] })
    await validateFlow('main', undefined, 2)
    expect(postMock).toHaveBeenLastCalledWith('/flows/main/validate', undefined, {
      params: { version: 2 },
    })
  })

  it('queries flow runs and audit logs with compact params', async () => {
    getMock.mockResolvedValueOnce({ items: [], total: 0, limit: 50, offset: 0 })
    await listFlowRuns({ call_id: ' c1 ', flow_id: '', status: 'completed', limit: 50 })
    expect(getMock).toHaveBeenCalledWith('/flow-runs', {
      params: { call_id: 'c1', status: 'completed', limit: 50 },
    })

    getMock.mockResolvedValueOnce({ stats: [] })
    await getFlowRunStats({ flow_id: 'main', from: '2026-12-21T00:00:00Z' })
    expect(getMock).toHaveBeenCalledWith('/flow-runs/stats', {
      params: { flow_id: 'main', from: '2026-12-21T00:00:00Z' },
    })

    getMock.mockResolvedValueOnce({ items: [], total: 0, limit: 50, offset: 0 })
    const audit = await listAuditLogs({ username: ' admin ', method: 'PUT', limit: 50, offset: 0 })
    expect(getMock).toHaveBeenCalledWith('/audit-logs', {
      params: { username: 'admin', method: 'PUT', limit: 50 },
    })
    expect(audit).toEqual({ items: [], total: 0, limit: 50, offset: 0, window: undefined })
  })
})
