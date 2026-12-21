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
import { getRecording, issueRecordingTicket } from './recordings'
import {
  getAgentReport,
  getAgentTimeline,
  getCallReport,
  getQueueReport,
} from './reports'
import { formatSize } from '@/utils/format'

const getMock = http.get as unknown as ReturnType<typeof vi.fn>
const postMock = http.post as unknown as ReturnType<typeof vi.fn>

describe('phase 4 API modules', () => {
  beforeEach(() => {
    getMock.mockReset()
    postMock.mockReset()
  })

  it('builds report queries and omits empty params', async () => {
    getMock.mockResolvedValue({})
    await getCallReport({
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-21T01:00:00Z',
      interval: 'hour',
      direction: '',
      tz: 'Asia/Shanghai',
    })
    expect(getMock).toHaveBeenLastCalledWith('/reports/calls', {
      params: {
        from: '2026-12-21T00:00:00Z',
        to: '2026-12-21T01:00:00Z',
        interval: 'hour',
        tz: 'Asia/Shanghai',
      },
    })

    await getQueueReport({
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-21T01:00:00Z',
      interval: 'day',
      queue_name: ' sales ',
    })
    expect(getMock).toHaveBeenLastCalledWith('/reports/queues', {
      params: {
        from: '2026-12-21T00:00:00Z',
        to: '2026-12-21T01:00:00Z',
        interval: 'day',
        queue_name: 'sales',
      },
    })

    await getAgentReport({
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-21T01:00:00Z',
      user_id: 7,
    })
    expect(getMock).toHaveBeenLastCalledWith('/reports/agents', {
      params: {
        from: '2026-12-21T00:00:00Z',
        to: '2026-12-21T01:00:00Z',
        user_id: 7,
      },
    })

    await getAgentTimeline(7, {
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-21T01:00:00Z',
    })
    expect(getMock).toHaveBeenLastCalledWith('/reports/agents/7/intervals', {
      params: {
        from: '2026-12-21T00:00:00Z',
        to: '2026-12-21T01:00:00Z',
      },
    })
  })

  it('calls recording metadata and ticket endpoints', async () => {
    getMock.mockResolvedValue({ recording_id: 'rec-1' })
    await getRecording('rec/1')
    expect(getMock).toHaveBeenCalledWith('/recordings/rec%2F1')

    postMock.mockResolvedValue({ ticket: 't', stream_url: '/stream' })
    await issueRecordingTicket('rec-1', true)
    expect(postMock).toHaveBeenCalledWith('/recordings/rec-1/ticket', { download: true })
  })

  it('formats byte sizes', () => {
    expect(formatSize(512)).toBe('512 B')
    expect(formatSize(2048)).toBe('2.0 KB')
    expect(formatSize(1024 * 1024 * 2)).toBe('2.0 MB')
    expect(formatSize(undefined)).toBe('-')
  })
})
