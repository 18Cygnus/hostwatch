import { at, fakeHub, problem } from './fakehub.mjs';
import { calls, json } from './fakebackups.mjs';
import { release, until } from './harness.mjs';

export const DAY = 86400000;
export const AGENTS = {
  chrome: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36',
  iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile/15E148 Safari/604.1',
  firefox: 'Mozilla/5.0 (Windows NT 10.0; rv:145.0) Gecko/20100101 Firefox/145.0',
};
export const person = (id, name, more = {}) => ({
  id: `usr_${id}`, email: `${name.split(' ')[0].toLowerCase()}@example.com`, display_name: name, role: 'viewer', created_via: 'invite',
  has_password: true, created_at: at(-30 * DAY), last_login_at: at(-60000), disabled_at: null, onboarding_dismissed_at: null, ...more,
});
export const session = (id, more = {}) => ({
  id: `ses_${id}`, created_at: at(-DAY), last_seen_at: at(-3600000), expires_at: at(20 * DAY), ip: '192.0.2.7', user_agent: AGENTS.firefox, current: false, ...more,
});
export const token = (id, more = {}) => ({
  id: `tok_${id}`, user_id: 'usr_1', name: `script ${id}`, scope: 'read', effective_scope: 'read', token_prefix: 'hwt_ab12', created_at: at(-DAY),
  expires_at: at(60 * DAY), last_used_at: null, revoked_at: null, ...more,
});
export const invite = (id, more = {}) => ({
  id: `inv_${id}`, token_prefix: 'hwi_cd34', role: 'viewer', email: null, status: 'pending', created_by: { id: 'usr_1', display_name: 'Ada Lovelace' },
  created_at: at(-DAY), expires_at: at(6 * DAY), used_at: null, used_by: null, ...more,
});

export function peopleHub({ users, sessions, tokens = [], invites = [], commands = [], ...more } = {}) {
  const hub = fakeHub(more);
  Object.assign(hub, {
    users: users ?? [person(1, 'Ada Lovelace', { role: hub.role }), person(2, 'Grace Hopper', { role: 'admin' }), person(3, 'Alan Turing')],
    sessions: sessions ?? [session('here', { current: true, user_agent: AGENTS.chrome }), session('phone', { user_agent: AGENTS.iphone, ip: '198.51.100.4' })],
    apiTokens: tokens, invites, commands, secrets: 0,
  });
  const none = () => new Response(null, { status: 204 });
  const page = (items) => json({ items, next_cursor: null });
  const body = (init) => JSON.parse(init.body);
  const route = (key, fn) => { hub.routes[key] = fn; };
  route('GET /api/v1/me/sessions', () => json({ items: hub.sessions }));
  route('DELETE /api/v1/me/sessions', () => { hub.sessions = hub.sessions.filter((s) => s.current); return none(); });
  route('GET /api/v1/me/tokens', () => json({ items: hub.apiTokens.filter((t) => t.user_id === 'usr_1') }));
  route('POST /api/v1/me/tokens', (init) => {
    const { name, scope, expires_in_days: days } = body(init);
    const made = token(`new${++hub.secrets}`, { name, scope, effective_scope: scope, expires_at: days ? at(days * DAY) : null });
    hub.apiTokens.push(made);
    wire(made);
    return json({ token: made, secret: `hwt_TESTSECRET${hub.secrets}` }, 201);
  });
  route('POST /api/v1/me/password', () => none());
  route('GET /api/v1/users', () => page(hub.users));
  route('GET /api/v1/admin/api-tokens', () => page(hub.apiTokens));
  route('GET /api/v1/invites', () => page(hub.invites));
  route('GET /api/v1/enrollment-tokens', () => page(hub.commands));
  route('POST /api/v1/invites', (init) => {
    const { role, email } = body(init);
    const made = invite(`new${++hub.secrets}`, { role, email: email ?? null });
    hub.invites.push(made);
    wire(made);
    return json({ invite: made, secret: `hwi_TESTSECRET${hub.secrets}`, url: `http://hub.test/invite#token=hwi_TESTSECRET${hub.secrets}` }, 201);
  });
  const wire = (made) => {
    const mine = made.id.startsWith('tok_');
    for (const [path, list] of mine ? [['me/tokens', 'apiTokens'], ['admin/api-tokens', 'apiTokens']] : [['invites', 'invites']])
      route(`DELETE /api/v1/${path}/${made.id}`, () => { hub[list] = hub[list].filter((x) => x.id !== made.id); return none(); });
  };
  [...tokens, ...invites].forEach(wire);
  for (const s of hub.sessions) route(`DELETE /api/v1/me/sessions/${s.id}`, () => { hub.sessions = hub.sessions.filter((x) => x.id !== s.id); return none(); });
  for (const u of hub.users) {
    route(`DELETE /api/v1/users/${u.id}/sessions`, () => none());
    route(`PATCH /api/v1/users/${u.id}`, (init) => {
      const change = body(init), me = hub.users.find((x) => x.id === u.id);
      const lastAdmin = me.role === 'admin' && !me.disabled_at && !hub.users.some((x) => x !== me && x.role === 'admin' && !x.disabled_at);
      if (lastAdmin && (change.role === 'viewer' || change.disabled)) return problem(409, 'last_admin', { detail: 'The hub needs at least one active admin.' });
      if (change.role) me.role = change.role;
      if ('disabled' in change) me.disabled_at = change.disabled ? at() : null;
      const lost = me.role !== 'admin' || !!me.disabled_at;
      const answer = { ...me, revoked_invites: lost ? hub.invites.filter((i) => i.status === 'pending' && i.created_by.id === me.id).length : 0, revoked_enrollment_tokens: lost ? hub.commands.filter((c) => c.status === 'active' && c.created_by.id === me.id).length : 0, revoked_api_tokens: me.disabled_at ? hub.apiTokens.filter((t) => t.user_id === me.id && !t.revoked_at).length : 0 };
      if (me.id === 'usr_1') hub.role = me.role;
      return json(answer);
    });
  }
  return hub;
}

export const ACCOUNT = '#/settings/account';
export const USERS = '#/settings/users';

export async function open(t, options = {}, hash = ACCOUNT) {
  const hub = peopleHub(options);
  options.setup?.(hub);
  const app = await release(t, hub);
  app.window.Date = Date;
  const logged = [];
  for (const level of ['log', 'info', 'warn', 'error', 'debug']) app.window.console[level] = (...args) => logged.push(args.join(' '));
  const $ = (selector) => app.document.querySelector(selector);
  const all = (selector) => [...app.document.querySelectorAll(selector)];
  const clean = (element) => element?.textContent.replace(/\s+/g, ' ').trim() ?? '';
  const text = (selector) => clean($(selector));
  const texts = (selector) => all(selector).map(clean);
  const type = (selector, value) => {
    const input = $(selector);
    if (input.type === 'checkbox') input.checked = value;
    else input.value = value;
    input.dispatchEvent(new app.window.Event('input', { bubbles: true }));
    if (input.type === 'checkbox') input.dispatchEvent(new app.window.Event('change', { bubbles: true }));
  };
  const press = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).click();
    await app.settle();
  };
  const submit = async (selector) => {
    await until(() => $(selector), selector);
    $(selector).dispatchEvent(new app.window.Event('submit', { bubbles: true, cancelable: true }));
    await app.settle();
  };
  const modal = () => ($('#modal-scrim').hidden ? '' : text('#modal-scrim'));
  const toasts = () => texts('.toast .t-msg').join(' | ');
  const sent = (key) => calls(hub, key).map((c) => c.body);
  const reread = async (key) => {
    const reads = calls(hub, key).length;
    app.run("STORE.pull(['all'])");
    await until(() => calls(hub, key).length > reads, 'read again');
    await new Promise((done) => setTimeout(done, 50));
  };
  const leaving = () => {
    const event = new app.window.Event('beforeunload', { cancelable: true });
    app.window.dispatchEvent(event);
    return event.defaultPrevented;
  };
  const everywhere = () => app.document.documentElement.outerHTML + app.window.location.href + JSON.stringify(app.window.history.state) + JSON.stringify({ ...app.window.localStorage }) + JSON.stringify({ ...app.window.sessionStorage }) + logged.join();
  await until(() => $('tr.row, .empty-page'), 'the overview');
  await app.go(hash);
  await until(() => $(hash === USERS && hub.role === 'admin' ? '#us-people .a-mrow' : '#ac-sessions .a-mrow'), 'the page');
  return { hub, app, $, all, text, texts, type, press, submit, modal, toasts, sent, reread, leaving, everywhere };
}
