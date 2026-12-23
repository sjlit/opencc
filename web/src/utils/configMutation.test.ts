import { beforeEach, describe, expect, it, vi } from 'vitest'

const refresh = vi.fn()
const confirmMock = vi.fn()
const successMock = vi.fn()
const errorMock = vi.fn()

vi.mock('element-plus', () => ({
  ElMessage: {
    success: (...args: unknown[]) => successMock(...args),
    error: (...args: unknown[]) => errorMock(...args),
  },
  ElMessageBox: {
    confirm: (...args: unknown[]) => confirmMock(...args),
  },
}))

vi.mock('@/stores/configStatus', () => ({
  useConfigStatusStore: () => ({ refresh }),
}))

import { ApiError } from '@/apis/request'
import { runConfigWrite } from './configMutation'

describe('runConfigWrite', () => {
  beforeEach(() => {
    refresh.mockReset()
    confirmMock.mockReset()
    successMock.mockReset()
    errorMock.mockReset()
  })

  it('returns saved data, shows success and refreshes convergence status', async () => {
    const result = await runConfigWrite(async () => ({ id: 1 }), { successMessage: '已保存' })
    expect(result).toEqual({ outcome: 'saved', data: { id: 1 } })
    expect(successMock).toHaveBeenCalledWith('已保存')
    expect(refresh).toHaveBeenCalled()
  })

  it('asks before reloading on a revision conflict', async () => {
    const onConflict = vi.fn()
    confirmMock.mockResolvedValueOnce(undefined)
    const result = await runConfigWrite(
      async () => {
        throw new ApiError(409, { code: 'CONFIG_REVISION_CONFLICT', message: 'conflict' })
      },
      { onConflict },
    )
    expect(result.outcome).toBe('conflict')
    expect(confirmMock).toHaveBeenCalled()
    expect(onConflict).toHaveBeenCalled()
    expect(successMock).not.toHaveBeenCalled()
    expect(errorMock).not.toHaveBeenCalled()
  })

  it('does not reload when the user cancels a conflict prompt', async () => {
    const onConflict = vi.fn()
    confirmMock.mockRejectedValueOnce(new Error('cancel'))
    const result = await runConfigWrite(
      async () => {
        throw new ApiError(409, { code: 'USER_REVISION_CONFLICT', message: 'conflict' })
      },
      { onConflict },
    )
    expect(result.outcome).toBe('conflict')
    expect(onConflict).not.toHaveBeenCalled()
  })

  it('reports generic errors', async () => {
    const result = await runConfigWrite(async () => {
      throw new ApiError(409, { code: 'TRUNK_IN_USE', message: 'in use' })
    })
    expect(result.outcome).toBe('error')
    expect(errorMock).toHaveBeenCalled()
  })
})
