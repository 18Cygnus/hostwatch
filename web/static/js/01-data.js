/* ───────── Data ───────── */
const HOSTS = [], INC = [], PROCS = {}, DEFAULT_PROCS = [], EVENTS = {}, DEFAULT_EVENTS = [], RECENT = [];
const byId = id => HOSTS.find(h => h.id === id);
const TEAM = {name:'', oncall:'', initials:'', role:''};
