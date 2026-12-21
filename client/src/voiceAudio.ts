// Client-side microphone processing for voice/video calls.
// Standard: browser noise suppression + Web Audio high-pass, noise gate, and compressor.
// Strong: RNNoise WASM (AudioWorklet, local only) with automatic fallback to standard.

export type NoiseMode = 'off' | 'standard' | 'strong';

export interface ProcessedVoiceAudio {
  track: MediaStreamTrack;
  effectiveMode: NoiseMode;
  dispose: () => void;
}

const NOISE_MODE_KEY = 'linoa.voice.noise';

export function loadNoiseMode(): NoiseMode {
  try {
    const raw = localStorage.getItem(NOISE_MODE_KEY);
    if (raw === 'off' || raw === 'standard' || raw === 'strong') return raw;
    if (raw === '0') return 'off';
  } catch {
    // ignore storage errors
  }
  return 'standard';
}

export function saveNoiseMode(mode: NoiseMode): void {
  try {
    localStorage.setItem(NOISE_MODE_KEY, mode);
  } catch {
    // ignore storage errors
  }
}

type AudioContextCtor = typeof AudioContext;

function audioContextCtor(): AudioContextCtor | null {
  if (typeof window === 'undefined') return null;
  const w = window as typeof window & { webkitAudioContext?: AudioContextCtor };
  return window.AudioContext || w.webkitAudioContext || null;
}

let sharedContext: AudioContext | null = null;
let activeProcessors = 0;
let gateModuleReady: Promise<void> | null = null;
let rnnoiseModuleReady: Promise<void> | null = null;

function getSharedContext(): AudioContext | null {
  const Ctor = audioContextCtor();
  if (!Ctor) return null;
  if (sharedContext && sharedContext.state !== 'closed') {
    if (sharedContext.state === 'suspended') sharedContext.resume().catch(() => {});
    return sharedContext;
  }
  try {
    sharedContext = new Ctor({ sampleRate: 48000, latencyHint: 'interactive' });
  } catch {
    try {
      sharedContext = new Ctor();
    } catch {
      return null;
    }
  }
  sharedContext.resume().catch(() => {});
  gateModuleReady = null;
  rnnoiseModuleReady = null;
  return sharedContext;
}

// Call from a user gesture (joining/starting a call) so the browser allows audio processing.
export function warmVoiceAudioContext(): void {
  getSharedContext();
}

function suspendIfIdle(ctx: AudioContext): void {
  activeProcessors = Math.max(0, activeProcessors - 1);
  if (activeProcessors === 0 && ctx.state === 'running') {
    ctx.suspend().catch(() => {});
  }
}

type WorkletNodeCtor = new (context: AudioContext, options: Record<string, unknown>) => AudioWorkletNode;

let suppressorModulePromise: Promise<{
  NoiseGateWorkletNode: WorkletNodeCtor;
  RnnoiseWorkletNode: WorkletNodeCtor;
  loadRnnoise: (options: { url: string; simdUrl: string }) => Promise<ArrayBuffer>;
}> | null = null;

async function loadSuppressorModule() {
  if (!suppressorModulePromise) {
    suppressorModulePromise = import('@sapphi-red/web-noise-suppressor').then((m) => ({
      NoiseGateWorkletNode: m.NoiseGateWorkletNode as unknown as WorkletNodeCtor,
      RnnoiseWorkletNode: m.RnnoiseWorkletNode as unknown as WorkletNodeCtor,
      loadRnnoise: m.loadRnnoise,
    }));
  }
  return suppressorModulePromise;
}

async function ensureGateModule(ctx: AudioContext): Promise<void> {
  if (!ctx.audioWorklet) throw new Error('AudioWorklet is not available');
  if (!gateModuleReady) {
    gateModuleReady = (async () => {
      const mod = await import('@sapphi-red/web-noise-suppressor/noiseGateWorklet.js?url');
      const url = (mod as { default?: string }).default ?? (mod as unknown as string);
      await ctx.audioWorklet.addModule(url);
    })().catch((err) => {
      gateModuleReady = null;
      throw err;
    });
  }
  return gateModuleReady;
}

let rnnoiseRuntimePromise: Promise<{
  RnnoiseWorkletNode: WorkletNodeCtor;
  wasmBinary: ArrayBuffer;
}> | null = null;

async function getRnnoiseRuntime() {
  if (!rnnoiseRuntimePromise) {
    rnnoiseRuntimePromise = (async () => {
      const [suppressor, workletMod, wasmMod, simdMod] = await Promise.all([
        loadSuppressorModule(),
        import('@sapphi-red/web-noise-suppressor/rnnoiseWorklet.js?url'),
        import('@sapphi-red/web-noise-suppressor/rnnoise.wasm?url'),
        import('@sapphi-red/web-noise-suppressor/rnnoise_simd.wasm?url'),
      ]);
      const workletUrl = (workletMod as { default?: string }).default ?? (workletMod as unknown as string);
      const wasmUrl = (wasmMod as { default?: string }).default ?? (wasmMod as unknown as string);
      const simdUrl = (simdMod as { default?: string }).default ?? (simdMod as unknown as string);
      const wasmBinary = await suppressor.loadRnnoise({ url: wasmUrl, simdUrl });
      return { RnnoiseWorkletNode: suppressor.RnnoiseWorkletNode, wasmBinary, workletUrl };
    })()
      .then(async (runtime) => {
        const ctx = sharedContext;
        if (ctx && ctx.audioWorklet) {
          try {
            await ctx.audioWorklet.addModule(runtime.workletUrl);
            rnnoiseModuleReady = Promise.resolve();
          } catch (err) {
            rnnoiseRuntimePromise = null;
            throw err;
          }
        }
        return { RnnoiseWorkletNode: runtime.RnnoiseWorkletNode, wasmBinary: runtime.wasmBinary };
      })
      .catch((err) => {
        rnnoiseRuntimePromise = null;
        throw err;
      });
  }
  return rnnoiseRuntimePromise;
}

interface Graph {
  ctx: AudioContext;
  nodes: AudioNode[];
  dest: MediaStreamAudioDestinationNode;
  track: MediaStreamTrack;
  extraDispose?: () => void;
}

function finalizeGraph(graph: Graph): ProcessedVoiceAudio {
  activeProcessors++;
  graph.ctx.resume().catch(() => {});
  let disposed = false;
  return {
    track: graph.track,
    effectiveMode: 'standard',
    dispose: () => {
      if (disposed) return;
      disposed = true;
      try {
        graph.nodes.forEach((n) => n.disconnect());
      } catch {
        // ignore disconnect errors
      }
      try {
        graph.dest.disconnect();
      } catch {
        // ignore
      }
      try {
        graph.extraDispose?.();
      } catch {
        // ignore
      }
      try {
        graph.track.stop();
      } catch {
        // ignore
      }
      suspendIfIdle(graph.ctx);
    },
  };
}

async function buildStandard(ctx: AudioContext, rawTrack: MediaStreamTrack): Promise<ProcessedVoiceAudio> {
  const source = ctx.createMediaStreamSource(new MediaStream([rawTrack]));
  const highpass = ctx.createBiquadFilter();
  highpass.type = 'highpass';
  highpass.frequency.value = 90;
  highpass.Q.value = 0.7;
  const compressor = ctx.createDynamicsCompressor();
  compressor.threshold.value = -24;
  compressor.knee.value = 10;
  compressor.ratio.value = 4;
  compressor.attack.value = 0.004;
  compressor.release.value = 0.12;
  const dest = ctx.createMediaStreamDestination();
  const nodes: AudioNode[] = [source, highpass, compressor, dest];

  let gate: AudioWorkletNode | null = null;
  try {
    await ensureGateModule(ctx);
    const suppressor = await loadSuppressorModule();
    gate = new suppressor.NoiseGateWorkletNode(ctx, {
      openThreshold: -42,
      closeThreshold: -55,
      holdMs: 180,
      maxChannels: 1,
    });
    nodes.push(gate);
  } catch {
    gate = null;
  }

  if (gate) {
    source.connect(highpass);
    highpass.connect(gate);
    gate.connect(compressor);
    compressor.connect(dest);
  } else {
    source.connect(highpass);
    highpass.connect(compressor);
    compressor.connect(dest);
  }
  const track = dest.stream.getAudioTracks()[0];
  if (!track) throw new Error('No processed audio track');
  const processed = finalizeGraph({ ctx, nodes, dest, track });
  return processed;
}

async function buildStrong(ctx: AudioContext, rawTrack: MediaStreamTrack): Promise<ProcessedVoiceAudio> {
  if (!ctx.audioWorklet) throw new Error('AudioWorklet is not available');
  if (ctx.sampleRate !== 48000) throw new Error('RNNoise requires a 48 kHz AudioContext');
  const runtime = await getRnnoiseRuntime();
  if (!rnnoiseModuleReady) {
    const mod = await import('@sapphi-red/web-noise-suppressor/rnnoiseWorklet.js?url');
    const url = (mod as { default?: string }).default ?? (mod as unknown as string);
    await ctx.audioWorklet.addModule(url);
  }
  const source = ctx.createMediaStreamSource(new MediaStream([rawTrack]));
  const highpass = ctx.createBiquadFilter();
  highpass.type = 'highpass';
  highpass.frequency.value = 80;
  highpass.Q.value = 0.7;
  const rnnoise = new runtime.RnnoiseWorkletNode(ctx, {
    maxChannels: 1,
    wasmBinary: runtime.wasmBinary,
  });
  const dest = ctx.createMediaStreamDestination();
  source.connect(highpass);
  highpass.connect(rnnoise);
  rnnoise.connect(dest);
  const track = dest.stream.getAudioTracks()[0];
  if (!track) throw new Error('No processed audio track');
  const processed = finalizeGraph({
    ctx,
    nodes: [source, highpass, rnnoise, dest],
    dest,
    track,
    extraDispose: () => {
      const maybeDestroy = rnnoise as AudioWorkletNode & { destroy?: () => void };
      maybeDestroy.destroy?.();
    },
  });
  return { ...processed, effectiveMode: 'strong' };
}

export async function createProcessedVoiceAudio(
  rawTrack: MediaStreamTrack,
  requested: NoiseMode,
): Promise<ProcessedVoiceAudio> {
  const passthrough = (): ProcessedVoiceAudio => ({
    track: rawTrack,
    effectiveMode: 'off',
    dispose: () => {},
  });
  if (requested === 'off') {
    return passthrough();
  }
  const ctx = getSharedContext();
  if (!ctx) return passthrough();
  if (requested === 'strong') {
    try {
      if (typeof AudioWorkletNode === 'undefined') throw new Error('AudioWorklet is not available');
      return await buildStrong(ctx, rawTrack);
    } catch {
      // fall through to standard (also covers non-48kHz contexts and missing WASM)
    }
  }
  try {
    return await buildStandard(ctx, rawTrack);
  } catch {
    return passthrough();
  }
}
