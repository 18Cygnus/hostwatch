import { readFileSync } from 'node:fs';
import path from 'node:path';

export const repo = path.join(import.meta.dirname, '../..');

export function operations(root = repo) {
  const contract = readFileSync(path.join(root, 'spec/openapi.yaml'), 'utf8').split(/^components:/m)[0];
  const found = [];
  let at = '', method = '';
  for (const line of contract.split('\n')) {
    const p = /^ {2}(\/\S+):$/.exec(line), m = /^ {4}(get|post|put|patch|delete):$/.exec(line), id = /^ {6}operationId: (\w+)/.exec(line);
    if (p) at = p[1];
    if (m) method = m[1].toUpperCase();
    if (id) found.push({ id: id[1], method, path: at, like: new RegExp(`^${at.replace(/\{[^}]+\}/g, '[^/]+')}$`) });
    if (/^ {6}x-hw-session-only: true/.test(line)) found.at(-1).sessionOnly = true;
  }
  return found;
}

export const operationOf = (list, method, pathname) => list.filter((o) => o.method === method && o.like.test(pathname)).sort((a, b) => a.path.split('{').length - b.path.split('{').length)[0];
