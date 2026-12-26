/**
 * Ring tone and notification helpers for the agent workspace.
 *
 * Browsers only allow audio after a user gesture, so the workspace unlocks
 * the AudioContext on the agent's own clicks (login, answer) and reuses that
 * context later when a call arrives.
 */
let audioContext: AudioContext | null = null
let ringTimer: ReturnType<typeof setInterval> | null = null
let ringOscillators: OscillatorNode[] = []

function context(): AudioContext | null {
  if (typeof window === 'undefined') return null
  const Ctor = window.AudioContext ?? (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
  if (!Ctor) return null
  if (!audioContext) audioContext = new Ctor()
  return audioContext
}

/** Creates or resumes the AudioContext; call from a user gesture. Resolves true once it can play. */
export async function unlockAudio(): Promise<boolean> {
  const ctx = context()
  if (!ctx) return false
  if (ctx.state === 'suspended') {
    try {
      await ctx.resume()
    } catch {
      return false
    }
  }
  return ctx.state === 'running'
}

function stopTone(): void {
  for (const oscillator of ringOscillators) {
    try {
      oscillator.stop()
    } catch {
      // Already stopped.
    }
  }
  ringOscillators = []
}

/** Plays a 2s-on / 4s-off ring tone until the returned stop function is called. */
export function startRingtone(): () => void {
  stopRingtone()
  const ctx = context()
  if (!ctx) return () => undefined
  if (ctx.state === 'suspended') void ctx.resume().catch(() => undefined)

  const play = (): void => {
    if (!audioContext || audioContext.state !== 'running') return
    stopTone()
    // The classic ring cadence: 440 Hz + 480 Hz for two seconds.
    for (const frequency of [440, 480]) {
      const oscillator = audioContext.createOscillator()
      const gain = audioContext.createGain()
      oscillator.frequency.value = frequency
      gain.gain.value = 0.06
      oscillator.connect(gain).connect(audioContext.destination)
      oscillator.start()
      oscillator.stop(audioContext.currentTime + 2)
      ringOscillators.push(oscillator)
    }
  }
  play()
  ringTimer = setInterval(play, 6000)
  return stopRingtone
}

export function stopRingtone(): void {
  if (ringTimer !== null) {
    clearInterval(ringTimer)
    ringTimer = null
  }
  stopTone()
}

/** Requests notification permission from a user gesture; never throws. */
export async function requestNotificationPermission(): Promise<void> {
  if (typeof Notification === 'undefined' || Notification.permission !== 'default') return
  try {
    await Notification.requestPermission()
  } catch {
    // Unsupported or blocked; the in-page popup still works.
  }
}

/** Shows a desktop notification when permitted; the in-page popup is the primary UI. */
export function notifyIncomingCall(title: string, body: string): void {
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return
  try {
    const notification = new Notification(title, { body, tag: 'opencc-incoming-call' })
    notification.onclick = () => window.focus()
  } catch {
    // Some browsers restrict notifications; ignore.
  }
}
