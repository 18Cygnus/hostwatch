const SERVERS_SHOWN = 10;
const SYSTEM_GROUPS = {External: 'Built in. Holds checks that have no server.', Ungrouped: 'Built in. Servers land here when no group is picked.'};
let allServers = false;

const activeCommands = get => pages(get, '/enrollment-tokens?status=active');
const hostsData = () => offers('hosts') ? {key: 'hosts', everyMs: 5000, stale: name => name === 'host.created' || name === 'host.deleted',
  load: async get => {
    const [groups, tags, commands] = await Promise.all([pages(get, '/groups'), pages(get, '/tags'), activeCommands(get)]);
    return {groups, tags, commands};
  }} : null;
const loadedHosts = () => STORE.state.screen?.key === 'hosts' ? STORE.state.screen.data : null;
const servers = () => [...STORE.state.hosts.values()];
const names = list => list.map(x => x.name).join(', ');
const commandName = command => `${command.token_prefix}…`;
const holds = (group, joint) => [group.host_count && counted(group.host_count, 'server'), group.check_count && counted(group.check_count, 'check')].filter(Boolean).join(joint);

const hoRow = (title, subs, middle, buttons) => html`<div class="a-mrow ho-row"><div><b>${title}</b>${subs.map(sub => html`<span class="mu">${sub}</span>`)}</div><div>${middle}</div><div>${buttons}</div></div>`;
const hoButton = (act, arg, say, label) => html`<button class="ghost btn a-test" data-act="${act}" data-arg="${arg}" aria-label="${say}">${label}</button>`;
const hoAdd = (act, label) => html`<button class="chart-act btn" data-act="${act}">${I.plus}${label}</button>`;
const groupRowHTML = g => hoRow(html`<bdi>${g.name}</bdi>`, [holds(g, ' · ') || 'Nothing in it'], g.is_system ? html`<span class="mu">${SYSTEM_GROUPS[g.name]}</span>` : '',
  g.is_system ? '' : html`${hoButton('grouprename', g.id, `Rename ${g.name}`, 'Rename')}${hoButton('groupdel', g.id, `Delete ${g.name}`, 'Delete')}`);
const serverRowHTML = h => hoRow(html`<bdi>${h.name}</bdi>`, [names(h.tags) || 'No tags'], html`<span><bdi>${h.group.name}</bdi></span>`, hoButton('hostedit', h.id, `Change ${h.name}`, 'Change'));
const tagRowHTML = t => hoRow(html`<bdi>${t.name}</bdi>`, [t.host_count ? counted(t.host_count, 'server') : 'No server has it'], '', hoButton('tagdel', t.id, `Delete the tag ${t.name}`, 'Delete'));
const commandRowHTML = c => hoRow(html`<span class="mono">${commandName(c)}</span>`,
  [`Works ${untilWords(Date.parse(c.expires_at))}${c.created_by ? `, made by ${c.created_by.display_name}` : ''}`, c.hosts.length ? `Used by ${names(c.hosts)}` : c.use_count ? `Used ${counted(c.use_count, 'time')}` : 'Not used yet'],
  html`<span>Adds to <bdi>${[c.default_group?.name ?? 'Ungrouped', ...c.default_tags.map(t => t.name)].join(' · ')}</bdi></span>`,
  hoButton('commandrevoke', c.id, `Revoke ${commandName(c)}`, 'Revoke'));
const hoSection = (title, note, rows, none, foot) => html`<section class="set-sec"><h2>${title}</h2><p class="mu bk-note">${note}</p>${rows.length ? rows : html`<p class="mu a-none">${none}</p>`}${foot}</section>`;
function hostSections({groups, tags, commands}){
  const list = servers().sort((a, b) => a.group.name.localeCompare(b.group.name) || a.name.localeCompare(b.name));
  return {
    'ho-groups': hoSection('Groups', 'A server is in one group. Rules, maintenance windows and the sidebar can be narrowed to a group.', groups.map(groupRowHTML), 'No groups.', hoAdd('groupnew', 'New group')),
    'ho-servers': hoSection('Servers', 'Change moves a server to another group, with its checks, and sets its tags.', list.slice(0, allServers ? list.length : SERVERS_SHOWN).map(serverRowHTML), 'No servers yet.',
      !allServers && list.length > SERVERS_SHOWN ? html`<button class="chart-act btn" data-act="hostsall">Show all ${list.length}</button>` : ''),
    'ho-tags': hoSection('Tags', 'A server can have several.', tags.map(tagRowHTML), 'No tags yet.', hoAdd('tagnew', 'New tag')),
    'ho-commands': hoSection('Add host commands', 'Each one lets new servers join until it ends. Revoke one that went to the wrong place.', commands.map(commandRowHTML), 'No Add host command works right now.', hoAdd('addhost', 'Add host')),
  };
}
function drawHosts(view){
  const data = loadedHosts(), head = html`<header class="set-head"><div><h1>Hosts</h1><p>Groups and tags sort your servers. An Add host command lets a new one in.</p></div></header>`;
  if (!data){
    const error = STORE.state.screen?.error;
    return setHTML(view, html`<div class="settings"><div class="set-wrap">${settingsTabsHTML()}${head}<p class="mu">${error ? `${error.message} Trying again.` : 'Loading…'}</p></div></div>`);
  }
  if (!view.querySelector('.ho')) setHTML(view, html`<div class="settings ho"><div class="set-wrap"><div id="ho-tabs"></div><div id="ho-head"></div><div id="ho-groups"></div><div id="ho-servers"></div><div id="ho-tags"></div><div id="ho-commands"></div></div></div>`);
  for (const [id, part] of Object.entries({'ho-tabs': settingsTabsHTML(), 'ho-head': head, ...hostSections(data)})) hubPaint(id, part);
}

function openNamed({title, lead, label, value = '', max, typed, action, said, save}){
  const ui = sheet(title, lead), {$} = ui;
  ui.paint(html`<form id="ho-form" style="display:contents" novalidate><div class="m-sec"><label for="ho-name">${label}</label><input class="m-inp" id="ho-name" value="${value}" maxlength="${max}" autocomplete="off" ${typed ? AS_TYPED : ''}></div>
    <div class="m-foot"><span class="sp"></span><button type="button" class="ghost btn" id="ho-keep">Cancel</button><button type="submit" class="ghost primary btn" id="ho-save">${action}</button></div></form>`, '#ho-name');
  $('#ho-keep').onclick = closeModal;
  $('#ho-form').onsubmit = async e => {
    e.preventDefault();
    const button = $('#ho-save');
    if (button.disabled || readOnly()) return;
    button.disabled = true;
    try { await save($('#ho-name').value.trim()); closeModal(); toast(said); }
    catch (error) {
      button.disabled = false;
      if (error.code.endsWith('_name_taken')) fieldErr($('#ho-name'), error.message);
      else showError(error, {button, inputs: {name: $('#ho-name')}});
    }
  };
}
function openRemove({title, lead, keep, remove, said, ask, run}){
  const ui = sheet(title, lead);
  let told;
  loadInto(ui, async () => { told = await ask(); }, () => {
    ui.paint(html`${told.body}<div class="m-foot"><span class="sp"></span><button class="ghost btn" id="ho-keep">${told.stop ? 'Close' : keep}</button>${told.stop ? '' : html`<button class="ghost danger btn" id="ho-yes">${remove}</button>`}</div>`, '#ho-keep');
    ui.$('#ho-keep').onclick = closeModal;
    if (!told.stop) ui.$('#ho-yes').onclick = async e => {
      const button = e.currentTarget;
      button.disabled = true;
      try { await run(); closeModal(); toast(said); }
      catch (error) { button.disabled = false; showError(error); }
    };
  });
}

async function groupUse(id){
  const [groups, checks, rules, windows, silences, commands] = await Promise.all([pages(hubGet, '/groups'), pages(hubGet, `/checks?group_id=${id}`),
    pages(hubGet, '/alert-rules'), pages(hubGet, '/maintenance-windows'), pages(hubGet, '/silences'), activeCommands(hubGet)]);
  const group = groups.find(g => g.id === id);
  if (!group) return {stop: true, body: html`<p>This group was deleted meanwhile.</p>`};
  if (group.host_count || group.check_count){
    const inside = servers().filter(h => h.group.id === id);
    return {stop: true, body: html`<p><bdi>${group.name}</bdi> still holds ${holds(group, ' and ')}. Move them to another group first.</p>
      ${inside.length ? html`<p>Servers: <bdi>${names(inside)}</bdi></p>` : ''}${checks.length ? html`<p>Checks: <bdi>${names(checks)}</bdi></p>` : ''}
      <p class="m-note">Change a server’s group under Servers: its checks move with it. A check without a server is moved on Uptime checks.</p>`};
  }
  const scoped = rules.filter(r => r.scope.type === 'group' && r.scope.id === id);
  const used = [
    ...scoped.map(r => html`Alert rule <b><bdi>${r.name}</bdi></b> is switched off and marked broken. What it is alerting about is closed.`),
    ...windows.filter(w => w.affects.hosts !== '*' && w.affects.groups?.includes(id)).map(w => html`Maintenance <b><bdi>${w.name}</bdi></b> ${w.affects.hosts.length || w.affects.groups.length > 1 ? 'no longer covers this group.' : 'then covers nothing.'}`),
    ...silences.filter(s => scoped.some(r => r.id === s.rule?.id)).map(s => html`The mute on <b><bdi>${s.rule.name}</bdi></b> ${untilWords(Date.parse(s.ends_at))} has nothing left to hold.`),
    ...commands.filter(c => c.default_group?.id === id).map(c => html`Add host command <span class="mono">${commandName(c)}</span> then adds servers to Ungrouped.`),
  ];
  return {body: used.length ? listed(used) : html`<p>No alert rule, maintenance window, mute or Add host command uses it.</p>`};
}
async function tagUse(id){
  const commands = await activeCommands(hubGet), tagged = servers().filter(h => h.tags.some(t => t.id === id));
  return {body: html`<p>${tagged.length ? html`It is taken off ${counted(tagged.length, 'server')}: <bdi>${names(tagged)}</bdi>` : 'No server has it.'}</p>
    ${commands.filter(c => c.default_tags.some(t => t.id === id)).map(c => html`<p>Add host command <span class="mono">${commandName(c)}</span> no longer adds it.</p>`)}`};
}

Object.assign(ACT, {
  hostsall: () => {
    allServers = true;
    render();
    document.querySelectorAll('#ho-servers .ho-row button')[SERVERS_SHOWN].focus();
  },
  groupnew: () => openNamed({title: 'New group', lead: 'Servers are moved into it under Servers.', label: 'Name', max: 60, action: 'Create group', said: 'Group created',
    save: name => hubSend('POST', '/groups', {name})}),
  grouprename: id => {
    const {name: old} = loadedHosts().groups.find(g => g.id === id);
    openNamed({title: 'Rename group', lead: 'Rules and maintenance windows that name it keep it.', label: 'Name', value: old, max: 60, action: 'Save', said: 'Renamed',
      save: async name => {
        await hubSend('PATCH', `/groups/${id}`, {name});
        if (S.scope === old) S.scope = name;
        render();
      }});
  },
  groupdel: id => openRemove({title: 'Delete group', lead: loadedHosts().groups.find(g => g.id === id).name, keep: 'Keep group', remove: 'Delete group', said: 'Group deleted',
    ask: () => groupUse(id), run: () => hubSend('DELETE', `/groups/${id}`)}),
  tagnew: () => openNamed({title: 'New tag', lead: 'Small letters, digits and hyphens. Set it on a server with Change.', label: 'Name', max: 32, typed: true, action: 'Create tag', said: 'Tag created',
    save: name => hubSend('POST', '/tags', {name})}),
  tagdel: id => openRemove({title: 'Delete tag', lead: loadedHosts().tags.find(t => t.id === id).name, keep: 'Keep tag', remove: 'Delete tag', said: 'Tag deleted',
    ask: () => tagUse(id), run: () => hubSend('DELETE', `/tags/${id}`)}),
  commandrevoke: id => openRemove({title: 'Revoke this command?', lead: commandName(loadedHosts().commands.find(c => c.id === id)), keep: 'Keep it', remove: 'Revoke', said: 'Command revoked',
    ask: async () => ({body: html`<p>It stops working at once. Servers already added with it keep reporting.</p>`}), run: () => hubSend('DELETE', `/enrollment-tokens/${id}`)}),
});
