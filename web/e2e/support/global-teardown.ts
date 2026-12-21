import { stopPreviewServer } from './previewServer'

export default async function globalTeardown(): Promise<void> {
  stopPreviewServer()
}
