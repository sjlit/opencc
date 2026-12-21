import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus from 'element-plus'
import { nextTick } from 'vue'

const apiMocks = vi.hoisted(() => ({
  getRecording: vi.fn(),
  issueRecordingTicket: vi.fn(),
}))

vi.mock('@/apis/recordings', () => ({
  getRecording: apiMocks.getRecording,
  issueRecordingTicket: apiMocks.issueRecordingTicket,
}))

import RecordingPlayer from './RecordingPlayer.vue'

const baseMeta = {
  recording_id: 'rec-1',
  domain: 'example.com',
  node: 'fs1',
  call_id: 'call-1',
  leg_id: 'leg-1',
  status: 'completed',
  available: true,
  size_bytes: 2048,
  started_at: '2026-12-21T10:00:00Z',
}

describe('RecordingPlayer', () => {
  beforeEach(() => {
    apiMocks.getRecording.mockReset()
    apiMocks.issueRecordingTicket.mockReset()
    vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => undefined)
    vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
    vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => undefined)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  function mountPlayer(recordingId = 'rec-1') {
    return mount(RecordingPlayer, {
      props: { recordingId },
      global: { plugins: [ElementPlus] },
    })
  }

  it('loads metadata and starts playback after the audio element renders', async () => {
    apiMocks.getRecording.mockResolvedValue(baseMeta)
    apiMocks.issueRecordingTicket.mockResolvedValue({
      ticket: 'ticket-1',
      expires_at: '2026-12-21T10:02:00Z',
      stream_url: '/api/v1/recordings/rec-1/stream?ticket=ticket-1',
    })
    const wrapper = mountPlayer()
    await flushPromises()
    expect(wrapper.text()).toContain('可播放')
    expect(wrapper.find('audio').exists()).toBe(false)

    const playButton = wrapper.findAll('button').find((button) => button.text().includes('加载播放'))
    expect(playButton).toBeTruthy()
    await playButton!.trigger('click')
    await flushPromises()
    await nextTick()

    expect(apiMocks.issueRecordingTicket).toHaveBeenCalledWith('rec-1', false)
    const audio = wrapper.find('audio')
    expect(audio.exists()).toBe(true)
    expect(audio.attributes('src')).toContain('ticket-1')
    expect(HTMLMediaElement.prototype.play).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('reloads when the recording id prop changes', async () => {
    apiMocks.getRecording.mockResolvedValue(baseMeta)
    const wrapper = mountPlayer('rec-1')
    await flushPromises()
    expect(apiMocks.getRecording).toHaveBeenLastCalledWith('rec-1')

    apiMocks.getRecording.mockResolvedValue({ ...baseMeta, recording_id: 'rec-2', status: 'purged', available: false })
    await wrapper.setProps({ recordingId: 'rec-2' })
    await flushPromises()
    expect(apiMocks.getRecording).toHaveBeenLastCalledWith('rec-2')
    expect(wrapper.text()).toContain('已清理')
    wrapper.unmount()
  })

  it('shows an error and allows retry when metadata loading fails', async () => {
    apiMocks.getRecording.mockRejectedValueOnce(new Error('recording unavailable'))
    const wrapper = mountPlayer()
    await flushPromises()
    expect(wrapper.text()).toContain('recording unavailable')

    apiMocks.getRecording.mockResolvedValueOnce(baseMeta)
    const retryButton = wrapper.findAll('button').find((button) => button.text().includes('重试'))
    expect(retryButton).toBeTruthy()
    await retryButton!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('可播放')
    wrapper.unmount()
  })
})
