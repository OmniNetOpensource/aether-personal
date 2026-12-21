// 本文件实现浏览器端 16kHz 单声道 PCM 整段麦克风录音与内存 WAV 编码，供语音输入一次性上传转写使用。

const targetSampleRate = 16000;
const chunkSamples = 1600; // 100ms @ 16kHz
const minRecordingChunks = 2; // 至少录满 200ms，过滤误触短点

export const maxDictationDurationMs = 180_000;

// LiveDictationController 管理单次录音生命周期：finish 停止采集并输出整段 WAV，cancel 立即丢弃并释放麦克风。
export interface LiveDictationController {
  readonly finish: () => Uint8Array | null;
  readonly cancel: () => void;
}

// pcmWorkletSource 在独立音频线程中将硬件采样率线性重采样至 16kHz Int16 PCM，每 100ms 零拷贝回传一帧。
const pcmWorkletSource = `
class AetherPcmCaptureProcessor extends AudioWorkletProcessor {
  constructor() {
    super();
    this.ratio = sampleRate / ${targetSampleRate};
    this.phase = 0;
    this.lastSample = 0;
    this.buffer = new Int16Array(${chunkSamples});
    this.offset = 0;
  }

  process(inputs) {
    const channel = inputs[0] && inputs[0][0];
    if (!channel || channel.length === 0) return true;

    let pos = this.phase;
    const len = channel.length;
    while (pos < len) {
      const idx = Math.floor(pos);
      const frac = pos - idx;
      const s0 = idx === 0 && pos < 1 ? this.lastSample : channel[idx];
      const s1 = idx + 1 < len ? channel[idx + 1] : channel[len - 1];
      const sample = idx === 0 && pos < 1 ? channel[0] : s0 + (s1 - s0) * frac;
      const clamped = sample < -1 ? -1 : sample > 1 ? 1 : sample;

      this.buffer[this.offset++] = clamped < 0 ? Math.round(clamped * 0x8000) : Math.round(clamped * 0x7fff);

      if (this.offset === ${chunkSamples}) {
        const out = this.buffer;
        this.port.postMessage(out, [out.buffer]);
        this.buffer = new Int16Array(${chunkSamples});
        this.offset = 0;
      }
      pos += this.ratio;
    }

    this.phase = pos - len;
    this.lastSample = channel[len - 1];
    return true;
  }
}
registerProcessor('aether-pcm-capture', AetherPcmCaptureProcessor);
`;

// encodeWav16kMono 将若干 16kHz 16-bit 单声道 PCM 块拼装为标准 RIFF/WAVE 字节数组，免去浏览器容器差异。
export function encodeWav16kMono(chunks: readonly Int16Array[]): Uint8Array {
  let totalSamples = 0;
  for (const chunk of chunks) {
    totalSamples += chunk.length;
  }
  const dataBytes = totalSamples * 2;
  const wav = new Uint8Array(44 + dataBytes);
  const view = new DataView(wav.buffer);

  const writeASCII = (offset: number, text: string) => {
    for (let i = 0; i < text.length; i += 1) {
      wav[offset + i] = text.charCodeAt(i);
    }
  };

  writeASCII(0, 'RIFF');
  view.setUint32(4, 36 + dataBytes, true);
  writeASCII(8, 'WAVE');
  writeASCII(12, 'fmt ');
  view.setUint32(16, 16, true); // PCM fmt chunk 长度
  view.setUint16(20, 1, true); // PCM 编码格式
  view.setUint16(22, 1, true); // 单声道
  view.setUint32(24, targetSampleRate, true);
  view.setUint32(28, targetSampleRate * 2, true); // ByteRate
  view.setUint16(32, 2, true); // BlockAlign
  view.setUint16(34, 16, true); // BitsPerSample
  writeASCII(36, 'data');
  view.setUint32(40, dataBytes, true);

  let byteOffset = 44;
  for (const chunk of chunks) {
    wav.set(new Uint8Array(chunk.buffer, chunk.byteOffset, chunk.byteLength), byteOffset);
    byteOffset += chunk.byteLength;
  }
  return wav;
}

// formatDictationError 将浏览器麦克风权限与设备异常转换为清晰可读的中文提示。
export function formatDictationError(error: unknown): string {
  if (error instanceof DOMException) {
    switch (error.name) {
      case 'NotAllowedError':
      case 'PermissionDeniedError':
        return '未获得麦克风权限，请在浏览器设置中允许访问麦克风';
      case 'NotFoundError':
      case 'DevicesNotFoundError':
        return '未检测到可用麦克风设备';
      case 'NotReadableError':
      case 'TrackStartError':
        return '麦克风正被其他应用占用，请关闭后重试';
      case 'OverconstrainedError':
        return '当前麦克风不支持所需的录音配置';
    }
  }
  if (error instanceof Error && error.message.trim()) {
    return error.message;
  }
  return '无法启动麦克风，请稍后重试';
}

// startLiveDictation 在用户手势内打开麦克风并持续采集 16kHz PCM；若等待授权期间 signal 被中止则立即释放设备。
export async function startLiveDictation(
  onInterrupted: (wav: Uint8Array | null) => void,
  signal?: AbortSignal,
): Promise<LiveDictationController> {
  if (
    typeof navigator === 'undefined' ||
    !navigator.mediaDevices ||
    typeof navigator.mediaDevices.getUserMedia !== 'function'
  ) {
    throw new Error('当前浏览器或非 HTTPS 环境不支持语音输入');
  }
  const AudioCtx =
    window.AudioContext ??
    (window as Window & { readonly webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
  if (!AudioCtx || typeof AudioWorkletNode === 'undefined') {
    throw new Error('当前浏览器不支持语音采集');
  }

  // 在同步点击手势链内先创建 AudioContext，避免 iOS Safari / PWA 将后续异步创建的上下文锁死在 suspended 状态。
  const audioContext = new AudioCtx();
  let stream: MediaStream | null = null;
  let sourceNode: MediaStreamAudioSourceNode | null = null;
  let workletNode: AudioWorkletNode | null = null;
  let muteGain: GainNode | null = null;
  let closed = false;

  const cleanupHardware = () => {
    if (workletNode) {
      workletNode.port.onmessage = null;
      workletNode.disconnect();
      workletNode = null;
    }
    if (sourceNode) {
      sourceNode.disconnect();
      sourceNode = null;
    }
    if (muteGain) {
      muteGain.disconnect();
      muteGain = null;
    }
    if (stream) {
      for (const track of stream.getTracks()) {
        track.onended = null;
        track.stop();
      }
      stream = null;
    }
    if (audioContext.state !== 'closed') {
      void audioContext.close().catch(() => {});
    }
  };

  try {
    stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        channelCount: 1,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });
    if (signal?.aborted) {
      cleanupHardware();
      throw new DOMException('已取消语音输入', 'AbortError');
    }

    const blobURL = URL.createObjectURL(
      new Blob([pcmWorkletSource], { type: 'application/javascript' }),
    );
    try {
      await audioContext.audioWorklet.addModule(blobURL);
    } finally {
      URL.revokeObjectURL(blobURL);
    }
    if (signal?.aborted) {
      cleanupHardware();
      throw new DOMException('已取消语音输入', 'AbortError');
    }

    if (audioContext.state === 'suspended') {
      await audioContext.resume();
    }

    sourceNode = audioContext.createMediaStreamSource(stream);
    workletNode = new AudioWorkletNode(audioContext, 'aether-pcm-capture', {
      numberOfInputs: 1,
      numberOfOutputs: 1,
      channelCount: 1,
    });
    // 静音路由至 destination，保证 Safari/Chrome 驱动 AudioWorklet 持续回调且不产生扬声器回声。
    muteGain = audioContext.createGain();
    muteGain.gain.value = 0;

    sourceNode.connect(workletNode);
    workletNode.connect(muteGain);
    muteGain.connect(audioContext.destination);

    let recordedChunks: Int16Array[] = [];
    const takeWav = (): Uint8Array | null => {
      const chunks = recordedChunks;
      recordedChunks = [];
      if (chunks.length < minRecordingChunks) return null;
      return encodeWav16kMono(chunks);
    };

    workletNode.port.onmessage = (event: MessageEvent<Int16Array>) => {
      if (closed) return;
      recordedChunks.push(event.data);
    };

    const audioTrack = stream.getAudioTracks()[0];
    if (audioTrack) {
      audioTrack.onended = () => {
        if (closed) return;
        closed = true;
        const wav = takeWav();
        cleanupHardware();
        onInterrupted(wav);
      };
    }

    return {
      finish: () => {
        if (closed) return null;
        closed = true;
        const wav = takeWav();
        cleanupHardware();
        return wav;
      },
      cancel: () => {
        if (closed) return;
        closed = true;
        recordedChunks = [];
        cleanupHardware();
      },
    };
  } catch (err) {
    cleanupHardware();
    throw err;
  }
}
