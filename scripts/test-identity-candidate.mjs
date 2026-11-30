import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const script = readFileSync(new URL('../hub/web/platform/identity.js', import.meta.url), 'utf8');
const uuid = '11111111-1111-4111-8111-111111111111';
const other = '22222222-2222-4222-8222-222222222222';
const receipt = (node = uuid) => ({ version: 1, node_uuid: node, mode: 'accepted_candidate_only', revision: 3, digest: 'ab'.repeat(32), received_at: 1800000000, publication_audit_id: 10, audit_id: 11 });
const response = (status, data) => ({ status, ok: status === 200, json: async () => ({ status: 'success', data }) });

class Element {
  children = []; textContent = ''; value = ''; hidden = false; disabled = false; style = {}; dataset = {}; listeners = new Map();
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children = [...items]; }
  setAttribute() {}
  addEventListener(event, handler) { this.listeners.set(event, handler); }
  click() { return this.listeners.get('click')?.({ preventDefault() {} }); }
}

async function fixture() {
  const elements = new Map(); const requests = []; const replies = [];
  const get = id => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  const document = { getElementById: get, createElement: () => new Element(), querySelectorAll: () => get('nodes').children };
  const fetch = async (url, options) => {
    requests.push({ url, options });
    if (url.endsWith('/receipt')) {
      const next = replies.shift(); assert.ok(next, 'unexpected receipt request');
      return typeof next === 'function' ? next() : next;
    }
    if (url.includes('/audits')) return response(200, {});
    assert.match(url, /identity\/nodes\?page=0$/);
    return response(200, [{ node_uuid: uuid, name: 'Test node', auth_mode: 'mtls_only', integrity_ok: true }, { node_uuid: other, name: 'Other node', auth_mode: 'mtls_only', integrity_ok: true }]);
  };
  vm.runInNewContext(script, { document, window: { addEventListener() {} }, fetch, AbortController, setTimeout, clearTimeout, console });
  await new Promise(resolve => setImmediate(resolve));
  return { get, requests, replies, load: () => get('readCandidate').click() };
}

const details = f => f.get('candidateDetails').children.map(el => el.textContent).join(' ');

test('candidate view is explicit, read-only and never claims application', async () => {
  const f = await fixture();
  assert.equal(f.requests.filter(r => r.url.endsWith('/receipt')).length, 0, 'must not fan out requests while selecting nodes');
  f.replies.push(response(200, { published_revision: 3, receipt: receipt() })); await f.load();
  assert.match(f.get('candidateNotice').textContent, /尚未确认实际应用/);
  assert.match(details(f), /节点报告版本 3/);
  const call = f.requests.at(-1);
  assert.equal(call.options.credentials, 'same-origin'); assert.equal(call.options.cache, 'no-store');
  assert.equal(call.options.method, undefined); assert.equal(call.options.body, undefined);
  f.replies.push(response(503, null)); await f.load();
  assert.match(f.get('candidateNotice').textContent, /未启用或暂不可用/); assert.equal(details(f), '');
  assert.equal(f.get('readCandidate').disabled, false);
});

test('absent and older receipts are distinct from current acceptance', async () => {
  const f = await fixture();
  f.replies.push(response(200, { published_revision: 3, receipt: null })); await f.load();
  assert.match(f.get('candidateNotice').textContent, /尚未收到/); assert.equal(details(f), '已发布版本 3');
  const old = receipt(); old.revision = 1;
  f.replies.push(response(200, { published_revision: 3, receipt: old })); await f.load();
  assert.match(f.get('candidateNotice').textContent, /旧候选/);
  for (const code of [401, 403, 404]) { f.replies.push(response(code, null)); await f.load(); assert.equal(details(f), ''); }
});

test('malformed, wrong-node, unsafe revision and applied claims fail closed', async () => {
  const f = await fixture();
  for (const data of [
    { published_revision: 3, receipt: receipt(other) },
    { published_revision: 3, receipt: { ...receipt(), mode: 'applied' } },
    { published_revision: 3, receipt: { ...receipt(), revision: 4 } },
    { published_revision: Number.MAX_SAFE_INTEGER + 1, receipt: receipt() },
    { published_revision: 3, receipt: { ...receipt(), digest: '<img src=x>' } },
  ]) {
    f.replies.push(response(200, data)); await f.load();
    assert.match(f.get('candidateNotice').textContent, /拒绝展示/); assert.equal(details(f), '');
  }
});

test('late response for another node cannot overwrite the current panel', async () => {
  const f = await fixture(); let resolveOld;
  f.replies.push(() => new Promise(resolve => { resolveOld = resolve; }));
  const oldRequest = f.load();
  await f.get('nodes').children[1].click();
  f.replies.push(response(200, { published_revision: 3, receipt: receipt(other) })); await f.load();
  const current = details(f);
  resolveOld(response(200, { published_revision: 3, receipt: receipt() })); await oldRequest;
  assert.equal(details(f), current); assert.match(f.get('candidateNotice').textContent, /尚未确认实际应用/);
  assert.equal(f.requests.find(r => r.url.endsWith('/receipt')).options.signal.aborted, true);
});
