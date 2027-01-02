/** @typedef {import('../../../tools/api').components['schemas']['Problem']} Problem */
/** @typedef {import('../../../tools/api').components['schemas']['Me']} Me */
/** @typedef {import('../../../tools/api').components['schemas']['LoginResponse']} LoginResponse */

class ApiError extends Error {
  /** @param {string} code @param {string} message @param {{status?: number, fields?: Problem['errors'], retryAfter?: number, incidentId?: string}} [more] */
  constructor(code, message, {status = 0, fields = [], retryAfter = 0, incidentId = ''} = {}) {
    super(message);
    this.code = code;
    this.status = status;
    this.fields = fields;
    this.retryAfter = retryAfter;
    this.incidentId = incidentId;
    /** @type {any} */
    this.read = undefined;
  }
  
  get unreachable() { return this.status === 0 || this.code === 'bad_response' && this.status >= 502; }
}

/** @param {string} method @param {number} status @param {Partial<Problem>} problem @param {number} retryAfter */
function problemText(method, status, problem, retryAfter) {
  if (status === 429) return `Too many requests. Try again in ${retryAfter > 90 ? `${Math.ceil(retryAfter / 60)} min` : `${retryAfter || 60} s`}.`;
  if (!problem.request_id) return `The hub did not answer properly (HTTP ${status}).`;
  if (status === 503) return problem.detail || 'The hub is busy. Try again in a moment.';
  if (status >= 500) return `The hub could not complete that (request ${problem.request_id}).`;
  if (problem.code === 'unauthenticated') return method === 'GET' ? 'Your session ended.' : 'Your session ended before this was saved.';
  if (problem.code === 'csrf_failed' || problem.code === 'origin_mismatch') return 'This page is out of date or was opened from another address. Reload and try again.';
  if (status === 403) return 'You do not have permission to do that.';
  return problem.detail || problem.title || `The hub refused that (HTTP ${status}).`;
}

/** @param {string} text @returns {any} */
function parseJSON(text) {
  try { return JSON.parse(text); } catch { return undefined; }
}

/** @param {{fetch: typeof fetch, onUnauthenticated: () => void, timeoutMs?: number}} options */
function createClient({fetch, onUnauthenticated, timeoutMs = 30000}) {
  /** @type {string} */
  let csrf = '';
  let signedOut = false;
  let changes = 0, settled = 0;
  let unansweredSince = 0;
  /** @type {Promise<unknown>} */
  let change = Promise.resolve();
  /** @type {Map<string, {tag: string, text: string}>} */
  let tagged = new Map();

  /** @param {string} url @param {RequestInit} [init] */
  async function send(url, init) {
    if (url === '/api/v1/me/password') {
      changes++;
      const answer = fetch(url, init);
      change = answer.then(() => settled++, () => settled++);
      return answer;
    }
    const seen = settled;
    const answer = await fetch(url, init);
    if (answer.status !== 401 || seen === changes) return answer;
    await change;
    return fetch(url, init);
  }

  const expire = () => {
    tagged = new Map();
    if (signedOut) return;
    signedOut = true;
    onUnauthenticated();
  };

  /** @param {string} method @param {string} path @param {unknown} [body] @param {AbortSignal} [cancel] @param {number} [waitMs] @param {'text' | 'blob'} [as] @returns {Promise<any>} */
  async function request(method, path, body, cancel, waitMs = timeoutMs, as = 'text') {
    const abort = new AbortController();
    if (cancel?.aborted) abort.abort();
    cancel?.addEventListener('abort', () => abort.abort());
    const timer = setTimeout(() => abort.abort(), waitMs);
    /** @type {Record<string, string>} */
    const headers = {};
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (method !== 'GET' && csrf) headers['X-CSRF-Token'] = csrf;
    const kept = tagged, known = method === 'GET' ? kept.get(path) : undefined;
    if (known) headers['If-None-Match'] = known.tag;
    let response, text = '';
    const started = Date.now();
    if (method === 'GET') unansweredSince ||= started;
    try {
      response = await send('/api/v1' + path, {method, headers, signal: abort.signal, body: body === undefined ? undefined : JSON.stringify(body)});
      if (response.status !== 429 && response.status < 502) unansweredSince = 0;
      if (as === 'blob' && response.ok) return {file: await response.blob(), name: response.headers.get('Content-Disposition')?.match(/filename="([^"]+)"/)?.[1] ?? ''};
      text = await response.text();
    } catch {
      if (cancel?.aborted && unansweredSince === started) unansweredSince = 0;
      throw abort.signal.aborted
        ? new ApiError('timeout', 'The hub took too long to answer.')
        : new ApiError('network', 'Could not reach the hub. Check the connection and try again.');
    } finally {
      clearTimeout(timer);
    }
    const {status} = response;
    if (known && status === 304) return parseJSON(known.text);
    const json = parseJSON(text);
    if (response.ok) {
      if (status === 204) return null;
      if (json === undefined) throw new ApiError('bad_response', `The hub did not answer properly (HTTP ${status}).`, {status});
      const tag = method === 'GET' && response.headers.get('ETag');
      if (tag) kept.set(path, {tag, text});
      return json;
    }
    const problem = /** @type {Partial<Problem>} */ (json?.request_id ? json : {});
    const retryAfter = Number(response.headers.get('Retry-After') ?? problem.retry_after_seconds) || 0;
    if (status === 401 && problem.code !== 'invalid_credentials') expire();
    throw new ApiError(problem.code ?? 'bad_response', problemText(method, status, problem, retryAfter), {status, fields: problem.errors, retryAfter, incidentId: problem.incident_id});
  }

  return {
    request,
    get unansweredSince() { return unansweredSince; },
    /** @param {string} path @param {AbortSignal} [cancel] */
    get: (path, cancel) => request('GET', path, undefined, cancel),
    /** @returns {Promise<Me>} */
    async me() {
      const me = await request('GET', '/me');
      csrf = me.csrf_token ?? '';
      signedOut = false;
      return me;
    },
    /** @param {string} email @param {string} password */
    async login(email, password) {
      /** @type {LoginResponse} */
      const login = await request('POST', '/auth/login', {email, password});
      csrf = login.csrf_token;
      signedOut = false;
    },
    /** @param {unknown} body */
    async bootstrap(body) {
      await request('POST', '/setup/bootstrap', body);
      signedOut = false;
    },
    async logout() {
      await request('POST', '/auth/logout');
      csrf = '';
      expire();
    },
    expire,
    fetch: send,
  };
}
