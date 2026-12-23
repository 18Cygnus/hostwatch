/* ───────── Data ───────── */
const HOSTS = [], INC = [], EVENTS = {}, DEFAULT_EVENTS = [], RECENT = [];
const byId = id => HOSTS.find(h => h.id === id);
const nameOf = id => byId(id)?.name ?? id ?? '';
const TEAM = {name:'', oncall:'', initials:'', role:''};
