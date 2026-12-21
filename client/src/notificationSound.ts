export type NotificationSoundName = 'none' | 'soft' | 'chime' | 'ping';

const KEY = 'linoa.notifySound.v1';

export function loadNotificationSound(): NotificationSoundName {
  try {
    const value = localStorage.getItem(KEY);
    if (value === 'none' || value === 'soft' || value === 'chime' || value === 'ping') return value;
  } catch {
    // ignore
  }
  return 'chime';
}

export function saveNotificationSound(name: NotificationSoundName): void {
  try {
    localStorage.setItem(KEY, name);
  } catch {
    // ignore
  }
}

let soundCtx: AudioContext | null = null;

function getSoundContext(): AudioContext | null {
  if (typeof window === 'undefined') return null;
  const Ctor =
    window.AudioContext ||
    (window as typeof window & { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
  if (!Ctor) return null;
  if (!soundCtx || soundCtx.state === 'closed') {
    try {
      soundCtx = new Ctor();
    } catch {
      return null;
    }
  }
  if (soundCtx.state === 'suspended') {
    soundCtx.resume().catch(() => {});
  }
  return soundCtx;
}

function tone(ctx: AudioContext, freq: number, start: number, duration: number, gainValue: number, type: OscillatorType = 'sine') {
  const osc = ctx.createOscillator();
  const gain = ctx.createGain();
  osc.type = type;
  osc.frequency.value = freq;
  const t0 = ctx.currentTime + start;
  gain.gain.setValueAtTime(0.0001, t0);
  gain.gain.exponentialRampToValueAtTime(gainValue, t0 + 0.02);
  gain.gain.exponentialRampToValueAtTime(0.0001, t0 + duration);
  osc.connect(gain);
  gain.connect(ctx.destination);
  osc.start(t0);
  osc.stop(t0 + duration + 0.03);
}

export function playNotificationSound(name: NotificationSoundName = loadNotificationSound()): void {
  if (name === 'none') return;
  const ctx = getSoundContext();
  if (!ctx) return;
  try {
    if (name === 'soft') {
      tone(ctx, 660, 0, 0.12, 0.05);
    } else if (name === 'ping') {
      tone(ctx, 1040, 0, 0.18, 0.06);
    } else {
      tone(ctx, 784, 0, 0.12, 0.05);
      tone(ctx, 1046, 0.12, 0.18, 0.05);
    }
  } catch {
    // Browsers may block audio before the first user interaction.
  }
}
