export const NOON = Date.parse('2027-01-02T15:30:00+07:00');
export const ZONE = 'Asia/Jakarta';
export const ORIGIN = 'http://play.test';
export const SHOWN = ['#gate:not([hidden])', '#view', '.dkm:not([hidden])', '#sysbar', '#modal-scrim:not([hidden])', '#dstate:not([hidden])', '#toasts', '#hw-selmenu:not([hidden])'];

export const matching = (globs = '') => new RegExp(`^(${(globs || '*').trim().split(/[\s,]+/).map((g) => g.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*')).join('|')})$`);

export const seeded = (seed = 1) => () => (seed = (seed * 48271) % 2147483647) / 2147483647;
