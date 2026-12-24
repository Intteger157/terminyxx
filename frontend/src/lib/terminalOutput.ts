// Match ackBlock in internal/connection/terminal_ws.go. Count original UTF-8
// bytes, not JS characters or the SGR escapes added by highlighting.
const ACK_BLOCK = 64 * 1024;
const ACK = new Uint8Array([1]);

/** The Wails event listener stays subscribed throughout setup and fallback. */
export function openTerminalOutput(
  getURL: () => Promise<string>,
  write: (text: string, done: (() => void) | undefined, generation: number) => void,
) {
  let socket: WebSocket | undefined;
  let closed = false;
  let resolveReady: () => void;
  const ready = new Promise<void>((resolve) => { resolveReady = resolve; });
  const finish = () => {
    clearTimeout(timeout);
    resolveReady();
  };
  const close = () => {
    if (closed) return;
    closed = true;
    socket?.close();
    finish();
  };
  const timeout = setTimeout(close, 1500);

  const connect = async () => {
    const url = await getURL();
    if (closed) return;
    const ws = new WebSocket(url);
    socket = ws;
    ws.binaryType = 'arraybuffer';
    ws.onclose = ws.onerror = close;
    const decoder = new TextDecoder('utf-8', { ignoreBOM: true });
    let bytes = 0;
    let generation: number | undefined;
    ws.onmessage = ({ data }) => {
      if (closed) return;
      if (generation === undefined) {
        if (typeof data !== 'string' || !/^ready(?::[1-9]\d*)?$/.test(data)) return close();
        generation = data === 'ready' ? 0 : Number(data.slice(6));
        if (!Number.isSafeInteger(generation)) return close();
        finish();
        return;
      }
      if (!(data instanceof ArrayBuffer)) return close();
      // Go keeps UTF-8 characters intact across frames.
      bytes += data.byteLength;
      const blocks = Math.floor(bytes / ACK_BLOCK);
      bytes %= ACK_BLOCK;
      write(decoder.decode(data), blocks ? () => {
        if (closed || ws.readyState !== WebSocket.OPEN) return;
        for (let i = 0; i < blocks; i++) ws.send(ACK);
      } : undefined, generation);
    };
  };
  void connect().catch(close);
  return { ready, close };
}
