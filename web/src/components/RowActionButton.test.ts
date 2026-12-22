import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { Delete } from '@element-plus/icons-vue'

import RowActionButton from './RowActionButton.vue'

describe('RowActionButton', () => {
  it('exposes the label as accessible name and forwards clicks', async () => {
    const wrapper = mount(RowActionButton, {
      props: { icon: Delete, label: '删除', type: 'danger' },
      global: {
        stubs: { ElTooltip: { template: '<div><slot /></div>' }, ElButton: { template: '<button><slot /></button>' } },
      },
    })
    const button = wrapper.get('button')
    expect(button.attributes('aria-label')).toBe('删除')
    await button.trigger('click')
    expect(wrapper.emitted('click')).toHaveLength(1)
  })
})
