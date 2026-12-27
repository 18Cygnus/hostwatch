import { readFileSync } from 'node:fs';
import path from 'node:path';
import Ajv from '@redocly/ajv/dist/2020.js';
import { load } from 'js-yaml';

export const spec = load(readFileSync(path.join(import.meta.dirname, '../../../spec/openapi.yaml'), 'utf8').replaceAll('[0-9A-HJKMNP-TV-Z]{26}', '[\\w-]+'));
const ajv = new Ajv.default({ strict: false, allErrors: true, formats: { 'date-time': /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$/, date: /^\d{4}-\d\d-\d\d$/, email: /^[^@\s]+@[^@\s]+$/, uri: true } });
ajv.addSchema(spec, 'spec');

const pointer = (...parts) => `spec#/${parts.map((p) => String(p).replaceAll('~', '~0').replaceAll('/', '~1')).join('/')}`;
export const follow = (node) => (node?.$ref ? follow(node.$ref.slice(2).split('/').reduce((at, key) => at[key], spec)) : node);

function shape(schema, into = { keys: new Map(), open: false, items: [] }) {
  const node = follow(schema);
  if (!node) return into;
  if (node.additionalProperties) into.open = true;
  for (const [key, value] of Object.entries(node.properties ?? {})) into.keys.set(key, [...into.keys.get(key) ?? [], value]);
  if (node.items) into.items.push(node.items);
  for (const part of [...node.allOf ?? [], ...node.oneOf ?? [], ...node.anyOf ?? []]) shape(part, into);
  return into;
}

export function unknown(value, schemas, at = '') {
  if (value === null || typeof value !== 'object') return [];
  const all = { keys: new Map(), open: false, items: [] };
  schemas.forEach((s) => shape(s, all));
  if (Array.isArray(value)) return value.flatMap((item, i) => unknown(item, all.items, `${at}/${i}`));
  if (!all.keys.size) return [];
  return Object.entries(value).flatMap(([key, child]) => (all.keys.has(key) ? unknown(child, all.keys.get(key), `${at}/${key}`) : all.open ? [] : [`${at}/${key} is not in the contract`]));
}

export const operations = Object.entries(spec.paths).map(([template, item]) => ({ template, item, pattern: new RegExp(`^${template.replace(/\{[^}]+\}/g, '[^/]+')}$`) }))
  .sort((a, b) => a.template.split('{').length - b.template.split('{').length);

function check(value, ref, schema) {
  const validate = ajv.getSchema(ref);
  const bad = validate(value) ? [] : validate.errors.slice(0, 6).map((e) => `${e.instancePath || '/'} ${e.message}${e.params?.missingProperty ? '' : e.params?.allowedValues ? ` ${e.params.allowedValues}` : ''}`);
  return [...bad, ...unknown(value, [schema])];
}

export function answerProblems(method, pathname, status, body) {
  const operation = operations.find((o) => o.pattern.test(pathname) && o.item[method.toLowerCase()]);
  if (!operation) return [`${method} ${pathname} is not in the contract`];
  const { responses } = operation.item[method.toLowerCase()];
  const code = responses[status] ? String(status) : null;
  if (!code) return [`${method} ${operation.template} does not answer ${status}`];
  let response = responses[code], where = ['paths', operation.template, method.toLowerCase(), 'responses', code];
  if (response.$ref) {
    where = response.$ref.slice(2).split('/');
    response = follow(response);
  }
  const type = Object.keys(response.content ?? {}).find((t) => t.includes('json'));
  if (!type) return body === undefined || status === 200 ? [] : [`${method} ${operation.template} ${status} carries no body`];
  return check(body, pointer(...where, 'content', type, 'schema'), response.content[type].schema).map((m) => `${method} ${pathname} ${status}: ${m}`);
}

export function eventProblems(event, data) {
  const name = `Stream${event.split(/[._]/).map((w) => w[0].toUpperCase() + w.slice(1)).join('')}`;
  const schema = spec.components.schemas[name];
  if (!schema) return [`the event ${event} is not in the contract`];
  return check(data, pointer('components', 'schemas', name), schema).map((m) => `event ${event}: ${m}`);
}

export const propertiesOf = (name) => [...shape(spec.components.schemas[name]).keys.keys()];
