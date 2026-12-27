import { readFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { bundle } from '../bundle.mjs';

const web = path.join(import.meta.dirname, '../..');
const TYPES = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.mjs': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.txt': 'text/plain; charset=utf-8', '.woff2': 'font/woff2' };
const SCRIPT = '<script src="/js/app.js"></script>';

export function page() {
  return readFile(path.join(web, 'static/index.html'), 'utf8').then((index) => {
    if (!index.includes(SCRIPT)) throw new Error('web/static/index.html no longer loads /js/app.js the way the playground expects');
    return index.replace(SCRIPT, '<script type="module" src="/tools/play/play.mjs"></script>').replace('</head>', '<link rel="stylesheet" href="/tools/play/play.css">\n</head>');
  });
}

function fileOf(pathname, old) {
  if (pathname === '/lama.html') return old;
  const tool = /^\/tools\/((?:play|test)\/[\w-]+\.(?:mjs|css))$/.exec(pathname)?.[1];
  if (tool) return path.join(web, 'tools', tool);
  const file = path.join(web, 'static', pathname);
  return file.startsWith(path.join(web, 'static') + path.sep) ? file : null;
}

export function serve({ port = 5173, old = path.join(web, 'app.html') } = {}) {
  const server = createServer(async (request, response) => {
    const send = (status, type, body) => response.writeHead(status, { 'Content-Type': type, 'Cache-Control': 'no-store' }).end(body);
    try {
      const { pathname } = new URL(request.url, 'http://play.test');
      if (pathname === '/js/app.js') return send(200, TYPES['.js'], bundle('release'));
      const extension = path.extname(pathname);
      if (pathname === '/app.html' || pathname === '/index.html' || !extension) return send(200, TYPES['.html'], await page());
      const file = fileOf(pathname, old);
      const body = file && await readFile(file).catch(() => null);
      return body ? send(200, TYPES[extension] ?? 'application/octet-stream', body) : send(404, TYPES['.txt'], 'Not found\n');
    } catch (error) {
      console.error(error);
      return send(500, TYPES['.txt'], `${error.message}\n`);
    }
  });
  return new Promise((resolve, reject) => server.once('error', reject).listen(port, '127.0.0.1', () => resolve(server)));
}

if (process.argv[1] === import.meta.filename) {
  const { values } = parseArgs({ options: { port: { type: 'string' }, old: { type: 'string' } } });
  const server = await serve({ port: values.port === undefined ? undefined : Number(values.port), old: values.old });
  console.log(`playground: http://127.0.0.1:${server.address().port}/app.html`);
}
