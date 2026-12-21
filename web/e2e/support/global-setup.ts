import { startPreviewServer } from './previewServer'

export default async function globalSetup(): Promise<void> {
  await startPreviewServer()
}
