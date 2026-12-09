// 本文件封装基于 WebCodecs VideoDecoder 的 30 FPS H.264 只读云桌面播放器，负责硬件解码上屏与跨国网络积压恢复。

const FLAG_KEYFRAME = 0x01;
const VIDEO_HEADER_BYTES = 9;
// 容忍跨国 TCP 合并到达的突发帧，仅在解码队列严重积压（超过 1.5s）时才暂停喂增量帧；
// 新关键帧到来时若队列已超过 KEYFRAME_FLUSH_QUEUE，则直接 reset 解码器跳到最新画面。
const MAX_DECODE_QUEUE = 45;
const KEYFRAME_FLUSH_QUEUE = 8;
const ACCEL_MODES: readonly HardwareAcceleration[] = [
  'prefer-hardware',
  'no-preference',
  'prefer-software',
];

// extractAvcCodec 从关键帧 Annex-B 字节流的 SPS NALU 中提取 RFC 6381 codec 字符串（如 avc1.42e01f）。
function extractAvcCodec(data: Uint8Array): string | null {
  for (let i = 0; i < data.length - 6; i++) {
    let startLen = 0;
    if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 1) {
      startLen = 3;
    } else if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 0 && data[i + 3] === 1) {
      startLen = 4;
    }
    if (startLen === 0) continue;
    const headerIdx = i + startLen;
    if (headerIdx + 3 >= data.length) break;
    if ((data[headerIdx] & 0x1f) === 7) {
      const hex = (value: number) => value.toString(16).padStart(2, '0');
      return `avc1.${hex(data[headerIdx + 1])}${hex(data[headerIdx + 2])}${hex(data[headerIdx + 3])}`;
    }
    i += startLen - 1;
  }
  return null;
}

export interface H264DesktopPlayerOptions {
  readonly container: HTMLElement;
  readonly channel: WebSocket;
  readonly width: number;
  readonly height: number;
  readonly onFirstFrame: () => void;
  readonly onFrame?: () => void;
  readonly onUnsupported: () => void;
}

// H264DesktopPlayer 绑定单条已就绪的只读桌面 WebSocket，将下行 H.264 视频流硬件解码后绘入 canvas。
export class H264DesktopPlayer {
  private container: HTMLElement;
  private readonly channel: WebSocket;
  private readonly width: number;
  private readonly height: number;
  private readonly onFirstFrame: () => void;
  private readonly onFrame?: () => void;

  private readonly canvas: HTMLCanvasElement;
  private readonly ctx: CanvasRenderingContext2D;

  private decoder: VideoDecoder | null = null;
  private configuredCodec: string | null = null;
  private accelIndex = 0;
  private hasRenderedWithCurrentAccel = false;
  private consecutiveErrors = 0;
  private lastTimestamp = -1;
  private waitingKeyframe = true;
  private hasRenderedFrame = false;
  private disposed = false;

  constructor(options: H264DesktopPlayerOptions) {
    this.container = options.container;
    this.channel = options.channel;
    this.width = options.width;
    this.height = options.height;
    this.onFirstFrame = options.onFirstFrame;
    this.onFrame = options.onFrame;

    this.canvas = document.createElement('canvas');
    this.canvas.width = this.width;
    this.canvas.height = this.height;
    const ctx = this.canvas.getContext('2d');
    if (!ctx) {
      throw new Error('unable to initialize 2D canvas context');
    }
    this.ctx = ctx;
    this.container.replaceChildren(this.canvas);

    if (typeof VideoDecoder === 'undefined' || typeof EncodedVideoChunk === 'undefined') {
      options.onUnsupported();
      return;
    }

    this.decoder = this.createDecoder();

    this.channel.onmessage = (event: MessageEvent<unknown>) => {
      if (event.data instanceof ArrayBuffer) {
        this.handleVideoPacket(event.data);
      }
    };
  }

  // attach 在抽屉缩略图与全屏视口间迁移同一块画布节点，避免切换形态时中断 WebSocket 或重建解码器。
  public attach(nextContainer: HTMLElement): void {
    if (this.disposed || this.container === nextContainer) return;
    this.container.replaceChildren();
    this.container = nextContainer;
    this.container.replaceChildren(this.canvas);
  }

  public dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    this.channel.onmessage = null;
    if (this.decoder && this.decoder.state !== 'closed') {
      try {
        this.decoder.close();
      } catch {
        // 忽略关闭阶段解码器已释放的异常
      }
    }
    this.decoder = null;
    this.container.replaceChildren();
  }

  private createDecoder(): VideoDecoder {
    return new VideoDecoder({
      output: (frame) => {
        try {
          if (!this.disposed) {
            this.ctx.drawImage(frame, 0, 0, this.width, this.height);
            this.hasRenderedWithCurrentAccel = true;
            this.consecutiveErrors = 0;
            this.onFrame?.();
            if (!this.hasRenderedFrame) {
              this.hasRenderedFrame = true;
              this.onFirstFrame();
            }
          }
        } finally {
          frame.close();
        }
      },
      error: () => {
        this.recoverDecoder(true);
      },
    });
  }

  // recoverDecoder 在解码异常时重建解码器并等待下一关键帧；若当前加速模式未成功出帧或连续报错，则按阶梯回退至软件解码。
  private recoverDecoder(countAsError: boolean): void {
    if (this.disposed) return;
    if (countAsError) {
      this.consecutiveErrors += 1;
      const shouldStepDown = !this.hasRenderedWithCurrentAccel || this.consecutiveErrors >= 2;
      if (shouldStepDown && this.accelIndex < ACCEL_MODES.length - 1) {
        this.accelIndex += 1;
        this.hasRenderedWithCurrentAccel = false;
        this.consecutiveErrors = 0;
      }
    }
    this.waitingKeyframe = true;
    this.configuredCodec = null;
    if (this.decoder && this.decoder.state !== 'closed') {
      try {
        this.decoder.close();
      } catch {
        // 忽略重置阶段异常
      }
    }
    this.decoder = this.createDecoder();
  }

  private handleVideoPacket(buffer: ArrayBuffer): void {
    if (this.disposed || !this.decoder || buffer.byteLength <= VIDEO_HEADER_BYTES) return;
    const view = new DataView(buffer);
    const flags = view.getUint8(0);
    const isKey = (flags & FLAG_KEYFRAME) !== 0;
    // 兼容旧沙箱突发帧可能产生相同微秒时间戳的情况，强制时间戳严格单调递增。
    const rawTimestamp = Number(view.getBigUint64(1, false));
    const timestamp = rawTimestamp > this.lastTimestamp ? rawTimestamp : this.lastTimestamp + 1;
    this.lastTimestamp = timestamp;
    const payload = new Uint8Array(buffer, VIDEO_HEADER_BYTES);

    if (this.waitingKeyframe && !isKey) {
      return;
    }
    // 仅在真正严重积压时停止喂增量帧，不在此处 close 解码器，避免把刚入队的关键帧一并中止。
    if (!isKey && this.decoder.decodeQueueSize > MAX_DECODE_QUEUE) {
      this.waitingKeyframe = true;
      return;
    }
    if (isKey) {
      const codec = extractAvcCodec(payload);
      if (!codec) return;
      // 新关键帧到来时若处于等关键帧态或已有明显积压，直接 reset 解码器清空旧队列并切到最新画面。
      const shouldFlush =
        this.decoder.state === 'configured' &&
        (this.waitingKeyframe || this.decoder.decodeQueueSize > KEYFRAME_FLUSH_QUEUE);
      if (shouldFlush) {
        try {
          this.decoder.reset();
          this.configuredCodec = null;
        } catch {
          this.recoverDecoder(false);
          return;
        }
      }
      if (this.configuredCodec !== codec || this.decoder.state === 'unconfigured') {
        try {
          this.decoder.configure({
            codec,
            codedWidth: this.width,
            codedHeight: this.height,
            hardwareAcceleration: ACCEL_MODES[this.accelIndex],
            optimizeForLatency: true,
          });
          this.configuredCodec = codec;
        } catch {
          this.recoverDecoder(true);
          return;
        }
      }
      this.waitingKeyframe = false;
    }
    if (this.decoder.state !== 'configured') return;
    try {
      this.decoder.decode(
        new EncodedVideoChunk({
          type: isKey ? 'key' : 'delta',
          timestamp,
          data: payload,
        }),
      );
    } catch {
      this.recoverDecoder(true);
    }
  }
}
