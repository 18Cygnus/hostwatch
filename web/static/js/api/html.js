/** Markup that is safe to insert. Only `html` and `raw` create it. */
class SafeHTML {
  /** @param {string} markup */
  constructor(markup) { this.markup = markup; }
  toString() { return this.markup; }
}
/** @type {Record<string, string>} */
const ENTITIES = {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'};
/** @param {unknown} value @returns {string} */
function markup(value) {
  if (value instanceof SafeHTML) return value.markup;
  if (Array.isArray(value)) return value.map(markup).join('');
  return String(value ?? '').replace(/[&<>"']/g, (c) => ENTITIES[c]);
}
/** @param {TemplateStringsArray} strings @param {...unknown} values */
function html(strings, ...values) { return new SafeHTML(strings.reduce((out, part, i) => out + markup(values[i - 1]) + part)); }
/** @param {string} literal */
function raw(literal) { return new SafeHTML(literal); }
/** @param {unknown[]} items @param {unknown} separator */
function joinHTML(items, separator) { return new SafeHTML(items.map(markup).join(markup(separator))); }
/** @param {Element} el @param {unknown} value */
function setHTML(el, value) { el.innerHTML = markup(value); }
/** @param {Element} el @param {InsertPosition} where @param {unknown} value */
function addHTML(el, where, value) { el.insertAdjacentHTML(where, markup(value)); }
/** @param {Element} el @param {unknown} value */
function swapHTML(el, value) { el.outerHTML = markup(value); }
