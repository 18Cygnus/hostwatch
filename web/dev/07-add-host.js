function openAddHost(){
  let mode = 'curl', grp = S.scope === 'All' ? 'Production' : S.scope, autoPing = true, hostName = 'app-jkt-03';
  const cmd = () => mode === 'curl'
    ? `curl -sSL https://hostwatch.local/install.sh | sh -s -- --token hw_9f4a2c --group ${grp}`
    : `services:\n  hostwatch-agent:\n    image: ghcr.io/hostwatch/agent:latest\n    network_mode: host\n    restart: unless-stopped\n    environment:\n      HW_TOKEN: hw_9f4a2c\n      HW_GROUP: ${grp}`;
  const grpOpts = ['Production','Edge','Internal'].map(g => ({value: g, label: g}));
  openModal(html`
    <div class="m-head"><div><h2>Add host</h2><p>Run one command on your server. It appears in Overview automatically.</p></div><button class="tw-x btn" id="m-x" aria-label="Close">${I.x}</button></div>
    <div class="m-grid">
      <div class="m-sec"><label for="ah-name">Hostname (for simulation)</label><input class="m-inp mono" id="ah-name" value="${hostName}" autocomplete="off"></div>
      <div class="m-sec"><label>Group</label>${hwSelectHTML('ah-grp', grpOpts, grp)}</div>
    </div>
    <div class="m-sec"><label>Install method</label><div class="seg" id="ah-seg"><button class="btn" data-m="curl" aria-pressed="${mode === 'curl'}">One-liner</button><button class="btn" data-m="docker" aria-pressed="${mode === 'docker'}">Docker Compose</button></div></div>
    <div class="m-sec"><label>Command</label><pre class="m-code" id="ah-code">${cmd()}</pre></div>
    <label class="m-chk"><input type="checkbox" id="ah-ping" ${autoPing ? 'checked' : ''}><span>Create external ping check automatically (Jakarta &amp; Singapore)</span></label>
    <div class="m-foot"><span class="mu" style="font-size:12px">Waiting for agent heartbeat…</span><span class="sp"></span><button class="ghost btn" id="ah-copy">Copy command</button><button class="ghost primary btn" id="ah-sim">Simulate check-in</button></div>
  `, {label: 'Add host'});
  const s = document.getElementById('modal-scrim');
  s.querySelector('#m-x').onclick = closeModal;
  s.querySelector('#ah-name').oninput = e => { hostName = e.target.value; };
  const code = s.querySelector('#ah-code'), setCmd = () => morphHeight(code, () => { code.textContent = cmd(); }, {instant: pillStill(), anchor: s.querySelector('.modal')});
  s.querySelector('#ah-grp').addEventListener('change', e => { grp = e.detail.value; setCmd(); });
  s.querySelector('#ah-seg').onclick = e => { const b = e.target.closest('button'); if (!b || b.dataset.m === mode) return; mode = b.dataset.m; s.querySelectorAll('#ah-seg button').forEach(x => x.setAttribute('aria-pressed', String(x.dataset.m === mode))); placePill(s.querySelector('#ah-seg'), pillStill() ? 'snap' : 'live'); setCmd(); };
  s.querySelector('#ah-ping').onchange = e => { autoPing = e.target.checked; };
  s.querySelector('#ah-copy').onclick = e => { navigator.clipboard?.writeText(cmd()).catch(() => {}); saidIn(e.currentTarget, 'Copied'); };
  s.querySelector('#ah-sim').onclick = () => {
    const id = (hostName.trim() || 'node-' + (HOSTS.length + 1)).toLowerCase().replace(/[^a-z0-9.-]/g, '-');
    if (byId(id)){ fieldErr(s.querySelector('#ah-name'), `"${id}" is already in Overview. Pick another name.`); return; }
    const ip = `103.28.14.${70 + HOSTS.length}`;
    HOSTS.push({id, group: grp, role: 'Linux server', region: 'Jakarta · Biznet Gio', ip, os: 'Ubuntu 24.04', cores: 4, ram: 8, cpu: 14, mem: 28, disk: 19, load: 0.32, net: 6, uptime: '0d 1h', status: 'ok', added: appNow()});
    if (autoPing) CHECKS.push({id: id + '-ping', name: id + ' ping', type: 'Ping', target: ip, host: id, group: grp, every: '30 s', ms: 18, sg: 34, up: '100%', last: 'just now', lastAt: appNow(), bornAt: appNow(), st: 'ok', fail: [], part: [], spike: []});
    closeModal({focus: `.hlist .host[data-arg="${CSS.escape(id)}"]`}); go('#/overview/' + id);
    toast(autoPing ? `Host "${id}" connected + external ping check created` : `Host "${id}" connected`);
  };
}

