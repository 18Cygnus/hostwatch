importScripts('/js/api/stream.js');

const QUIET_MS = 20000;
const pages = new Set();
let running = false, greeted = false, heardAt = 0;

const tell = (message, to = pages) => to.forEach((port) => port.postMessage({...message, retryAt: stream.retryAt, attempt: stream.attempt}));
const open = () => {
  running = true;
  greeted = false;
  heardAt = Date.now();
  stream.open();
};
const stream = createStream({
  fetch,
  onFrame(frame) {
    greeted ||= frame.event === 'hello';
    tell({type: 'frame', frame});
    if (frame.event === 'bye') open();
  },
  onBeat() {
    heardAt = Date.now();
    tell({type: 'beat'});
  },
  onDown() {
    greeted = false;
    tell({type: 'down'});
  },
  onUnauthenticated() {
    stream.stop();
    running = false;
    tell({type: 'unauthenticated'});
    pages.clear();
  },
});

addEventListener('connect', ({ports: [port]}) => {
  port.onmessage = ({data}) => {
    if (data === 'stop') {
      pages.delete(port);
      if (!pages.size) {
        stream.stop();
        running = false;
      }
      return;
    }
    if (data === 'ping') return tell({type: 'pong'}, [port]);
    if (data === 'wake' && pages.has(port)) return stream.wake();
    pages.add(port);
    if (!running || stream.retryAt || Date.now() - heardAt >= QUIET_MS) open();
    else if (greeted) {
      tell({type: 'beat'}, [port]);
      tell({type: 'frame', frame: {event: 'hello', data: '', id: ''}}, [port]);
    }
  };
});
