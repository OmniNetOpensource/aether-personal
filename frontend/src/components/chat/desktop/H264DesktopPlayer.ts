// 本文件封装基于 WebCodecs VideoDecoder 的 30 FPS H.264 云桌面播放器，负责硬件解码上屏、积压恢复、键鼠坐标映射、中文输入与剪贴板同步。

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

// X11 Keysym 常量：ASCII 可打印字符 0x20-0x7E 与 X11 Keysym 一一对应，此处补充功能键与修饰键。
const NAMED_KEYSYMS: Record<string, number> = {
  Backspace: 0xff08,
  Tab: 0xff09,
  Enter: 0xff0d,
  Escape: 0xff1b,
  Delete: 0xffff,
  Insert: 0xff63,
  Home: 0xff50,
  End: 0xff57,
  PageUp: 0xff55,
  PageDown: 0xff56,
  ArrowLeft: 0xff51,
  ArrowUp: 0xff52,
  ArrowRight: 0xff53,
  ArrowDown: 0xff54,
  Shift: 0xffe1,
  Control: 0xffe3,
  Alt: 0xffe9,
  Meta: 0xffeb,
  CapsLock: 0xffe5,
  ContextMenu: 0xff67,
  F1: 0xffbe,
  F2: 0xffbf,
  F3: 0xffc0,
  F4: 0xffc1,
  F5: 0xffc2,
  F6: 0xffc3,
  F7: 0xffc4,
  F8: 0xffc5,
  F9: 0xffc6,
  F10: 0xffc7,
  F11: 0xffc8,
  F12: 0xffc9,
};

const CODE_KEYSYMS: Record<string, number> = {
  ShiftLeft: 0xffe1,
  ShiftRight: 0xffe2,
  ControlLeft: 0xffe3,
  ControlRight: 0xffe4,
  AltLeft: 0xffe9,
  AltRight: 0xffea,
  MetaLeft: 0xffeb,
  MetaRight: 0xffec,
  Space: 0x0020,
  Minus: 0x002d,
  Equal: 0x003d,
  BracketLeft: 0x005b,
  BracketRight: 0x005d,
  Backslash: 0x005c,
  Semicolon: 0x003b,
  Quote: 0x0027,
  Backquote: 0x0060,
  Comma: 0x002c,
  Period: 0x002e,
  Slash: 0x002f,
};

// extractAvcCodec 从关键帧 Annex-B 字节流的 SPS NALU 中提取 RFC 6381 codec 字符串（如 avc1.42e01f）。
function extractAvcCodec(data: Uint8Array): string | null {
  for (let i = 0; i < data.length - 6; i++) {
    let startLen = 0;
    if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 1) {
      startLen = 3;
    } else if (
      data[i] === 0 &&
      data[i + 1] === 0 &&
      data[i + 2] === 0 &&
      data[i + 3] === 1
    ) {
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

// resolveKeysym 将浏览器 KeyboardEvent 映射为 X11 Keysym；无法映射或处于 IME 组合态时返回 null。
function resolveKeysym(event: KeyboardEvent): number | null {
  if (event.code in CODE_KEYSYMS) {
    return CODE_KEYSYMS[event.code];
  }
  if (event.key in NAMED_KEYSYMS) {
    return NAMED_KEYSYMS[event.key];
  }
  if (event.key.length === 1) {
    const codePoint = event.key.charCodeAt(0);
    if (codePoint >= 0x20 && codePoint <= 0x7e) {
      return codePoint;
    }
  }
  if (event.code.startsWith('Key') && event.code.length === 4) {
    return event.code.charCodeAt(3) + 32;
  }
  if (event.code.startsWith('Digit') && event.code.length === 6) {
    return event.code.charCodeAt(5);
  }
  return null;
}

// mapMouseButton 将浏览器 MouseEvent.button（左0 中1 右2）转为 X11 按钮编号（左1 中2 右3）。
function mapMouseButton(button: number): number | null {
  if (button === 0) return 1;
  if (button === 1) return 2;
  if (button === 2) return 3;
  return null;
}

export interface H264DesktopPlayerOptions {
  readonly container: HTMLElement;
  readonly channel: WebSocket;
  readonly width: number;
  readonly height: number;
  readonly controlling: boolean;
  readonly onFirstFrame: () => void;
  readonly onFrame?: () => void;
  readonly onClipboard?: (text: string) => void;
  readonly onUnsupported: () => void;
}

// H264DesktopPlayer 绑定单条已就绪的桌面 WebSocket：下行硬解绘入 canvas，上行按控制模式透传键鼠与中文输入。
export class H264DesktopPlayer {
  private container: HTMLElement;
  private readonly channel: WebSocket;
  private readonly width: number;
  private readonly height: number;
  private readonly controlling: boolean;
  private readonly onFirstFrame: () => void;
  private readonly onFrame?: () => void;
  private readonly onClipboard?: (text: string) => void;

  private readonly canvas: HTMLCanvasElement;
  private readonly ctx: CanvasRenderingContext2D;
  private readonly imeInput: HTMLInputElement | null = null;
  private readonly cleanups: Array<() => void> = [];

  private decoder: VideoDecoder | null = null;
  private configuredCodec: string | null = null;
  private accelIndex = 0;
  private hasRenderedWithCurrentAccel = false;
  private consecutiveErrors = 0;
  private lastTimestamp = -1;
  private waitingKeyframe = true;
  private hasRenderedFrame = false;
  private disposed = false;
  private composing = false;
  private pendingMove: { x: number; y: number } | null = null;
  private moveRafId: number | null = null;

  constructor(options: H264DesktopPlayerOptions) {
    this.container = options.container;
    this.channel = options.channel;
    this.width = options.width;
    this.height = options.height;
    this.controlling = options.controlling;
    this.onFirstFrame = options.onFirstFrame;
    this.onFrame = options.onFrame;
    this.onClipboard = options.onClipboard;

    this.canvas = document.createElement('canvas');
    this.canvas.width = this.width;
    this.canvas.height = this.height;
    this.canvas.className = 'desktop-canvas';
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

    if (this.controlling) {
      const input = document.createElement('input');
      input.type = 'text';
      input.className = 'desktop-ime-input';
      input.autocomplete = 'off';
      input.autocapitalize = 'off';
      input.spellcheck = false;
      input.setAttribute('aria-hidden', 'true');
      this.container.appendChild(input);
      this.imeInput = input;
      this.bindControlEvents();
    }

    this.channel.onmessage = (event: MessageEvent<unknown>) => {
      if (event.data instanceof ArrayBuffer) {
        this.handleVideoPacket(event.data);
      } else if (typeof event.data === 'string' && this.controlling && this.onClipboard) {
        this.handleTextPacket(event.data);
      }
    };
  }

  // attach 在抽屉缩略图与全屏视口间迁移同一块画布节点，避免切换形态时中断 WebSocket 或重建解码器。
  public attach(nextContainer: HTMLElement): void {
    if (this.disposed || this.container === nextContainer) return;
    this.container.replaceChildren();
    this.container = nextContainer;
    this.container.replaceChildren(this.canvas);
    if (this.imeInput) {
      this.container.appendChild(this.imeInput);
    }
  }

  public focus(): void {
    this.imeInput?.focus({ preventScroll: true });
  }

  public dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    if (this.moveRafId !== null) {
      cancelAnimationFrame(this.moveRafId);
      this.moveRafId = null;
    }
    this.channel.onmessage = null;
    for (const cleanup of this.cleanups) {
      cleanup();
    }
    this.cleanups.length = 0;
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

  private handleTextPacket(raw: string): void {
    try {
      const parsed = JSON.parse(raw) as { type?: unknown; text?: unknown };
      if (parsed.type === 'clipboard' && typeof parsed.text === 'string' && parsed.text) {
        this.onClipboard?.(parsed.text);
      }
    } catch {
      // 忽略无法解析的文本控制帧
    }
  }

  private sendControl(payload: Record<string, unknown>): void {
    if (!this.controlling || this.disposed || this.channel.readyState !== WebSocket.OPEN) return;
    this.channel.send(JSON.stringify(payload));
  }

  private toCanvasPoint(clientX: number, clientY: number): { x: number; y: number } {
    const rect = this.canvas.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) {
      return { x: 0, y: 0 };
    }
    const x = Math.max(
      0,
      Math.min(this.width - 1, Math.floor(((clientX - rect.left) / rect.width) * this.width)),
    );
    const y = Math.max(
      0,
      Math.min(this.height - 1, Math.floor(((clientY - rect.top) / rect.height) * this.height)),
    );
    return { x, y };
  }

  private flushPendingMove(): void {
    this.moveRafId = null;
    if (!this.pendingMove) return;
    const { x, y } = this.pendingMove;
    this.pendingMove = null;
    this.sendControl({ type: 'mouse_move', x, y });
  }

  private bindControlEvents(): void {
    const listen = <T extends EventTarget>(
      target: T,
      type: string,
      handler: EventListener,
      options?: AddEventListenerOptions,
    ) => {
      target.addEventListener(type, handler, options);
      this.cleanups.push(() => target.removeEventListener(type, handler, options));
    };

    const onPointerMove = (event: Event) => {
      const pointer = event as PointerEvent;
      this.pendingMove = this.toCanvasPoint(pointer.clientX, pointer.clientY);
      if (this.moveRafId === null) {
        this.moveRafId = requestAnimationFrame(() => this.flushPendingMove());
      }
    };

    const onPointerDown = (event: Event) => {
      const pointer = event as PointerEvent;
      const button = mapMouseButton(pointer.button);
      if (button === null) return;
      pointer.preventDefault();
      this.focus();
      const { x, y } = this.toCanvasPoint(pointer.clientX, pointer.clientY);
      this.pendingMove = null;
      this.sendControl({ type: 'mouse_button', x, y, button, down: true });
    };

    const onPointerUp = (event: Event) => {
      const pointer = event as PointerEvent;
      const button = mapMouseButton(pointer.button);
      if (button === null) return;
      pointer.preventDefault();
      const { x, y } = this.toCanvasPoint(pointer.clientX, pointer.clientY);
      this.pendingMove = null;
      this.sendControl({ type: 'mouse_button', x, y, button, down: false });
    };

    const onContextMenu = (event: Event) => {
      event.preventDefault();
    };

    const onWheel = (event: Event) => {
      const wheel = event as WheelEvent;
      wheel.preventDefault();
      const { x, y } = this.toCanvasPoint(wheel.clientX, wheel.clientY);
      const step = (delta: number) =>
        delta === 0 ? 0 : Math.sign(delta) * Math.min(5, Math.max(1, Math.round(Math.abs(delta) / 40)));
      const dx = step(wheel.deltaX);
      const dy = step(wheel.deltaY);
      if (dx !== 0 || dy !== 0) {
        this.sendControl({ type: 'mouse_wheel', x, y, dx, dy });
      }
    };

    listen(this.canvas, 'pointermove', onPointerMove);
    listen(this.canvas, 'pointerdown', onPointerDown);
    listen(this.canvas, 'pointerup', onPointerUp);
    listen(this.canvas, 'contextmenu', onContextMenu);
    listen(this.canvas, 'wheel', onWheel, { passive: false });

    const ime = this.imeInput;
    if (!ime) return;

    const onCompositionStart = () => {
      this.composing = true;
    };

    const onCompositionEnd = (event: Event) => {
      this.composing = false;
      const text = (event as CompositionEvent).data || ime.value;
      ime.value = '';
      if (text) {
        this.sendControl({ type: 'text', text });
      }
    };

    const onInput = () => {
      if (this.composing) return;
      const text = ime.value;
      ime.value = '';
      // 兜底移动设备软键盘等不触发标准 ASCII keydown 的文本输入
      if (text) {
        this.sendControl({ type: 'text', text });
      }
    };

    const onPaste = (event: Event) => {
      const clipboard = (event as ClipboardEvent).clipboardData;
      const text = clipboard?.getData('text/plain');
      if (!text) return;
      event.preventDefault();
      ime.value = '';
      // 先同步剪贴板再触发 Ctrl+V，兼容无浏览器剪贴板读取权限的场景。
      this.sendControl({ type: 'clipboard', text });
      this.sendControl({ type: 'key', keysym: 0xffe3, down: true });
      this.sendControl({ type: 'key', keysym: 0x0076, down: true });
      this.sendControl({ type: 'key', keysym: 0x0076, down: false });
      this.sendControl({ type: 'key', keysym: 0xffe3, down: false });
    };

    const onKeyDown = (event: Event) => {
      const keyEvent = event as KeyboardEvent;
      if (this.composing || keyEvent.isComposing || keyEvent.key === 'Process') {
        return;
      }
      // 放行原生粘贴热键交由 paste 事件读取本机剪贴板并同步到云端。
      if ((keyEvent.metaKey || keyEvent.ctrlKey) && !keyEvent.altKey && keyEvent.code === 'KeyV') {
        return;
      }
      const keysym = resolveKeysym(keyEvent);
      if (keysym === null) return;
      keyEvent.preventDefault();
      this.sendControl({ type: 'key', keysym, down: true });
    };

    const onKeyUp = (event: Event) => {
      const keyEvent = event as KeyboardEvent;
      if (this.composing || keyEvent.isComposing || keyEvent.key === 'Process') {
        return;
      }
      if ((keyEvent.metaKey || keyEvent.ctrlKey) && !keyEvent.altKey && keyEvent.code === 'KeyV') {
        return;
      }
      const keysym = resolveKeysym(keyEvent);
      if (keysym === null) return;
      keyEvent.preventDefault();
      this.sendControl({ type: 'key', keysym, down: false });
    };

    const onBlur = () => {
      this.composing = false;
      ime.value = '';
      this.sendControl({ type: 'release_all' });
    };

    listen(ime, 'compositionstart', onCompositionStart);
    listen(ime, 'compositionend', onCompositionEnd);
    listen(ime, 'input', onInput);
    listen(ime, 'paste', onPaste);
    listen(ime, 'keydown', onKeyDown);
    listen(ime, 'keyup', onKeyUp);
    listen(window, 'blur', onBlur);
  }
}
