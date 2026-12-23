import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import { ElMessage } from 'element-plus'

import type { QueryPolicy } from '@/apis/types'
import { setSystemTimezone } from '@/utils/systemTime'
import TimeRangePicker from './TimeRangePicker.vue'

const DatePickerStub = defineComponent({
  name: 'ElDatePicker',
  props: [
    'modelValue',
    'shortcuts',
    'disabledDate',
    'type',
    'rangeSeparator',
    'startPlaceholder',
    'endPlaceholder',
    'clearable',
  ],
  emits: ['update:modelValue', 'change'],
  template: '<div class="date-picker-stub" />',
})

const policy: QueryPolicy = {
  default_preset: 'last24h',
  default_span_seconds: 24 * 3600,
  max_span_seconds: 31 * 24 * 3600,
  max_lookback_seconds: 180 * 24 * 3600,
  presets: ['today', 'last24h', 'last7d', 'last30d'],
}

function mountPicker(modelValue: { from: string; to: string } | null) {
  return mount(TimeRangePicker, {
    props: { modelValue, policy },
    global: { stubs: { ElDatePicker: DatePickerStub } },
  })
}

describe('TimeRangePicker', () => {
  setSystemTimezone('Asia/Shanghai')
  it('renders one picker with a max-span hint', () => {
    const wrapper = mountPicker({
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-22T00:00:00Z',
    })
    expect(wrapper.findAllComponents(DatePickerStub)).toHaveLength(1)
    expect(wrapper.text()).toContain('最多 31 天')
    const picker = wrapper.findComponent(DatePickerStub)
    const shortcuts = picker.props('shortcuts') as Array<{ text: string }>
    expect(shortcuts.map((item) => item.text)).toEqual([
      '今天',
      '最近 24 小时',
      '最近 7 天',
      '最近 30 天',
    ])
    wrapper.unmount()
  })

  it('emits normalized RFC3339 values on valid changes', async () => {
    const wrapper = mountPicker({
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-22T00:00:00Z',
    })
    const picker = wrapper.findComponent(DatePickerStub)
    const from = new Date(2026, 11, 21, 9, 0, 0)
    const to = new Date(2026, 11, 21, 10, 0, 0)
    picker.vm.$emit('change', [from, to])
    await wrapper.vm.$nextTick()

    const expected = {
      from: '2026-12-21T09:00:00+08:00',
      to: '2026-12-21T10:00:00+08:00',
    }
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([expected])
    expect(wrapper.emitted('change')?.[0]).toEqual([expected])
    wrapper.unmount()
  })

  it('rejects a range larger than the policy max span', async () => {
    const warning = vi.spyOn(ElMessage, 'warning')
    const wrapper = mountPicker({
      from: '2026-12-21T00:00:00Z',
      to: '2026-12-22T00:00:00Z',
    })
    const picker = wrapper.findComponent(DatePickerStub)
    const from = new Date(2026, 9, 1, 0, 0, 0)
    const to = new Date(2026, 11, 21, 0, 0, 0)
    picker.vm.$emit('change', [from, to])
    await wrapper.vm.$nextTick()

    expect(warning).toHaveBeenCalled()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
    warning.mockRestore()
  })
})
