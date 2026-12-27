import { readFileSync, readdirSync, existsSync } from 'node:fs';
import path from 'node:path';

const web = path.join(import.meta.dirname, '..');

export const read = (file) => readFileSync(path.join(web, file), 'utf8');

const scripts = (dir, pattern) => (existsSync(path.join(web, dir)) ? readdirSync(path.join(web, dir)).filter((n) => pattern.test(n)).sort().map((n) => `${dir}/${n}`) : []);

export function bundle(build) {
  return [
    ...scripts('static/js/api', /\.js$/),
    ...scripts('static/js', /^\d\d-.*\.js$/),
    ...(build === 'dev' ? scripts('dev', /\.js$/) : []),
    ...scripts('static/js', /^boot\.js$/),
  ].map(read).join('');
}
