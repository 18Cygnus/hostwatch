/**
 * Server-sent events read over fetch, because EventSource hides the `:keepalive` comments the 45 s rule needs
 * and cannot send Last-Event-ID on a connection the page opens itself.
 */

/**
 * @typedef {{event: string, data: string, id: string}} Frame
 * @param {(frame: Frame) => void} onFrame
 * @param {(ms: number) => void} onRetry
 */
function createSSEParser(onFrame, onRetry) {
  let buffer = '', event = '', id = '';
  /** @type {string[]} */
  let data = [];
  /** @param {string} line */
  const take = (line) => {
    if (line === '') {
      if (data.length) onFrame({event: event || 'message', data: data.join('\n'), id});
      event = '';
      data = [];
      return;
    }
    const colon = line.indexOf(':');
    const field = colon < 0 ? line : line.slice(0, colon);
    const value = colon < 0 ? '' : line.slice(colon + 1).replace(/^ /, '');
    if (field === 'data') data.push(value);
    else if (field === 'event') event = value;
    else if (field === 'id') id = value;
    else if (field === 'retry' && /^\d+$/.test(value)) onRetry(Number(value));
  };
  /** @param {string} chunk */
  return (chunk) => {
    buffer += chunk;
    const lines = buffer.split(/\r\n|\n|\r(?!$)/);
    buffer = lines.pop() ?? '';
    lines.forEach(take);
  };
}

const STREAM_IDLE_MS = 45000;
const STREAM_MAX_DELAY_MS = 30000;

/**
 * @param {{fetch: typeof fetch, onFrame: (frame: Frame) => void, onBeat: () => void, onDown: () => void, onUnauthenticated: () => void}} options
 */
function createStream({fetch, onFrame, onBeat, onDown, onUnauthenticated}) {
  let lastId = '', base = 1000, attempt = 0, retryAt = 0, heardAt = 0, stopped = true;
  /** @type {AbortController | undefined} */
  let current;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let timer;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let watchdog;

  const drop = () => {
    clearTimeout(timer);
    clearTimeout(watchdog);
    current?.abort();
  };

  /** @param {number} retryAfterMs */
  const schedule = (retryAfterMs) => {
    drop();
    attempt++;
    const delay = Math.max(retryAfterMs, Math.min(STREAM_MAX_DELAY_MS, base * 2 ** (attempt - 1)));
    retryAt = Date.now() + delay;
    timer = setTimeout(open, delay);
    onDown();
  };

  async function open() {
    drop();
    stopped = false;
    retryAt = 0;
    const mine = (current = new AbortController());
    const alive = () => !stopped && mine === current && !mine.signal.aborted;
    const listen = () => {
      heardAt = Date.now();
      clearTimeout(watchdog);
      watchdog = setTimeout(() => { if (alive()) schedule(0); }, STREAM_IDLE_MS);
    };
    listen();
    let retryAfter = 0;
    try {
      /** @type {Record<string, string>} */
      const headers = {Accept: 'text/event-stream'};
      if (lastId) headers['Last-Event-ID'] = lastId;
      const response = await fetch('/api/v1/stream', {headers, signal: mine.signal});
      if (response.status === 401) return onUnauthenticated();
      retryAfter = Number(response.headers.get('Retry-After')) * 1000 || 0;
      if (response.ok && response.body) {
        const decoder = new TextDecoder();
        const feed = createSSEParser((frame) => {
          if (!alive()) return;
          attempt = 0;
          lastId = frame.id;
          onFrame(frame);
        }, (ms) => { base = ms; });
        const reader = response.body.getReader();
        for (let part = await reader.read(); !part.done && alive(); part = await reader.read()) {
          listen();
          onBeat();
          feed(decoder.decode(part.value, {stream: true}));
        }
      }
    } catch {}
    if (alive()) schedule(retryAfter);
  }

  return {
    open,
    stop() {
      stopped = true;
      drop();
    },
    /** Timers freeze while a laptop sleeps, so a silent connection is checked against the wall clock on waking. */
    wake() {
      if (!stopped && (retryAt || Date.now() - heardAt >= STREAM_IDLE_MS)) open();
    },
    get retryAt() { return retryAt; },
    get attempt() { return attempt; },
  };
}
