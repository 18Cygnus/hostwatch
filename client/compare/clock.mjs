import { NOON, ZONE } from './shared.mjs';

process.env.TZ = ZONE;
export const clock = { offset: 0 };
export class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [FixedDate.now()])); }
  static now() { return NOON + clock.offset; }
}
globalThis.Date = FixedDate;
