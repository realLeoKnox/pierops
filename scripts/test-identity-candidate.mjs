import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';
import {webcrypto} from 'node:crypto';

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

async function fixture(identity = {}) {
  const elements = new Map(); const requests = []; const replies = [];
  const get = id => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  const document = { getElementById: get, createElement: () => new Element(), querySelectorAll: () => get('nodes').children };
  const fetch = async (url, options) => {
    requests.push({ url, options });
    if (/\/(receipt|active|context|preview|review-publish)$/.test(url)) {
      const next = replies.shift(); assert.ok(next, 'unexpected receipt request');
      return typeof next === 'function' ? next() : next;
    }
    if (url.includes('/audits')) return response(200, {});
    assert.match(url, /identity\/nodes\?page=0$/);
    return response(200, [{ node_uuid: uuid, name: 'Test node', auth_mode: 'mtls_only', integrity_ok: true, ...identity }, { node_uuid: other, name: 'Other node', auth_mode: 'mtls_only', integrity_ok: true }]);
  };
  vm.runInNewContext(script, { document, window: { addEventListener() {} }, fetch, crypto:webcrypto, AbortController, setTimeout, clearTimeout, console });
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

const activeData=()=>{
 const now=Math.floor(Date.now()/1000);
 return {published_revision:3,last_report_at:now,report_may_be_stale:false,active_configuration_valid:true,activity:{node_uuid:uuid,received_at:now,audit_id:12,serial_number:'ab'.repeat(16),certificate_fingerprint:'sha256:'+'cd'.repeat(32),active_expires_at:now+3600,accepted_expires_at:now+3600,report:{version:1,accepted_revision:3,active_revision:3,active_envelope_digest:'ab'.repeat(32),apply_status:'active',failure_code:'',effective_monitoring:{report_interval_seconds:2,basic_info_minutes:1}}}};
};
const activeDetails=f=>f.get('activeDetails').children.map(el=>el.textContent).join(' ');
test('active report is separate, explicit and never independent proof',async()=>{
 const f=await fixture();assert.equal(f.requests.filter(r=>r.url.endsWith('/active')).length,0);
 f.replies.push(response(200,activeData()));await f.get('readActive').click();
 assert.match(f.get('activeNotice').textContent,/不是独立运行证明/);assert.match(activeDetails(f),/Agent 报告活动版本 3/);
 const call=f.requests.at(-1);assert.equal(call.options.credentials,'same-origin');assert.equal(call.options.cache,'no-store');assert.equal(call.options.method,undefined);
 f.replies.push(response(503,null));await f.get('readActive').click();assert.equal(activeDetails(f),'');assert.match(f.get('activeNotice').textContent,/未取得/);
});
test('active UI distinguishes absent, candidate, expired, failed, stale and recovery',async()=>{
 const f=await fixture();const show=async data=>{f.replies.push(response(200,data));await f.get('readActive').click();return f.get('activeNotice').textContent;};
 let d=activeData();d.activity=null;d.last_report_at=0;d.report_may_be_stale=true;d.active_configuration_valid=false;assert.match(await show(d),/未收到活动报告/);
 d=activeData();Object.assign(d.activity.report,{active_revision:0,active_envelope_digest:'',apply_status:'accepted_not_applied'});d.activity.active_expires_at=0;d.active_configuration_valid=false;assert.match(await show(d),/已接受但尚未应用/);
 d=activeData();d.activity.active_expires_at=Math.floor(Date.now()/1000)-1;d.activity.report.apply_status='expired';d.activity.report.failure_code='configuration_expired';d.active_configuration_valid=false;assert.match(await show(d),/节点已报告回退/);
 d=activeData();d.activity.report.apply_status='apply_failed';d.activity.report.failure_code='local_validation_failed';assert.match(await show(d),/应用失败/);
 d=activeData();d.last_report_at=0;d.report_may_be_stale=true;assert.match(await show(d),/可能陈旧/);
 d=activeData();d.activity.report.apply_status='recovery_required';d.activity.report.failure_code='local_state_unverifiable';assert.match(await show(d),/受控恢复/);
 d=activeData();d.activity.report.apply_status='recovery_required';d.activity.report.failure_code='history_recovery_required';d.activity.active_expires_at=Math.floor(Date.now()/1000)-1;const gapNotice=await show(d);assert.match(gapNotice,/已过期/);assert.match(gapNotice,/受控恢复/);
});
test('active UI rejects malformed or wrong-node reports and stale response races',async()=>{
 const f=await fixture();for(const mutate of [d=>d.activity.node_uuid=other,d=>d.activity.report.active_revision=4,d=>d.activity.report.apply_status='applied',d=>d.activity.report.effective_monitoring.report_interval_seconds=0,d=>d.activity.report.failure_code='<img>',d=>d.activity.active_expires_at='invalid']){
  const d=activeData();mutate(d);f.replies.push(response(200,d));await f.get('readActive').click();assert.match(f.get('activeNotice').textContent,/拒绝展示/);assert.equal(activeDetails(f),'');
 }
 let resolve;f.replies.push(()=>new Promise(r=>{resolve=r;}));const pending=f.get('readActive').click();await f.get('nodes').children[1].click();resolve(response(200,activeData()));await pending;assert.equal(activeDetails(f),'');
});

test('trust revocation and lag are explicit machine reports',async()=>{
 const f=await fixture();const d=activeData();
 d.trust_generation=2;d.trust_update_required=true;d.active_configuration_valid=false;
 d.activity.report.trust_generation=1;d.activity.report.apply_status='trust_update_required';d.activity.report.failure_code='configuration_key_untrusted';
 d.activity.report.effective_monitoring={report_interval_seconds:7,basic_info_minutes:3};
 f.replies.push(response(200,d));await f.get('readActive').click();
 assert.match(f.get('activeNotice').textContent,/信任版本落后/);assert.match(f.get('activeNotice').textContent,/已退役或撤销/);
 assert.match(activeDetails(f),/Hub 信任版本 2/);assert.match(activeDetails(f),/节点信任版本（自报） 1/);
});


const configContext=()=>({node_uuid:uuid,revision:0,trust_generation:1,signing_key_id:'config-ed25519-sha256:'+'ab'.repeat(32),keys:[{id:'config-ed25519-sha256:'+'ab'.repeat(32),state:'active'}],current:null,history:[],activity:null});
const configDraft=f=>f.get('configDraft').listeners.get('submit')({preventDefault(){}});
const prepareEditor=async()=>{const f=await fixture();f.replies.push(response(200,configContext()));await f.get('configLoad').click();f.get('configReport').value='3';f.get('configBasic').value='5';f.get('configLifetime').value='60';return f;};
const previewReply=()=>({mode:'unsigned_preview',review_id:'x'.repeat(43),review_expires_at:Math.floor(Date.now()/1000)+120,basis:configContext(),proposal:{node_uuid:uuid,revision:1},local_policy_known:false,effective_capabilities:[],blocked_capabilities:[]});
test('configuration draft preview never publishes and unknown policy remains unknown',async()=>{
 const f=await prepareEditor();f.get('configCode').value='must-not-leak';f.replies.push(response(200,previewReply()));await configDraft(f);
 assert.match(f.get('configNotice').textContent,/尚未签名或发布/);assert.match(f.get('configDiff').children.map(x=>x.textContent).join(' '),/未知/);
 const req=f.requests.at(-1);assert.ok(req.url.endsWith('/preview'));assert.equal(req.options.headers['X-2FA-Code'],undefined);assert.ok(!req.options.body.includes('must-not-leak'));
 assert.equal(f.requests.filter(r=>r.url.endsWith('/review-publish')).length,0);
 f.get('configReport').listeners.get('input')();assert.equal(f.get('configReview').hidden,true);assert.equal(f.get('configPublish').disabled,true);
});
test('reviewed publish requires UUID and approval, preserves retry key and clears OTP',async()=>{
 const f=await prepareEditor();f.replies.push(response(200,previewReply()));await configDraft(f);
 await f.get('configPublish').click();assert.match(f.get('configNotice').textContent,/完整 UUID/);
 f.get('configApproved').checked=true;f.get('configConfirm').value=uuid;f.get('configCode').value='123456';f.replies.push(response(401,null));await f.get('configPublish').click();
 const first=f.requests.at(-1);assert.ok(first.url.endsWith('/review-publish'));assert.equal(first.options.headers['X-2FA-Code'],'123456');assert.equal(f.get('configCode').value,'');assert.ok(!first.options.body.includes('123456'));
 f.replies.push(response(200,{node_uuid:uuid,revision:1,audit_id:42,digest:'ab'.repeat(32)}));await f.get('configPublish').click();assert.equal(first.options.headers['Idempotency-Key'],f.requests.at(-1).options.headers['Idempotency-Key']);assert.match(f.get('configNotice').textContent,/尚未确认节点接受或应用/);
});
test('late configuration context and preview cannot overwrite another selected node',async()=>{
 const f=await fixture();let resolve;f.replies.push(()=>new Promise(r=>resolve=r));const pending=f.get('configLoad').click();await f.get('nodes').children[1].click();resolve(response(200,configContext()));await pending;assert.equal(f.get('configBasis').children.length,0);assert.equal(f.get('configPreview').disabled,true);
});

test('retained overlay with application disabled never displays current application',async()=>{
 const f=await fixture();const d=activeData();d.activity.report.apply_status='apply_disabled';d.activity.report.failure_code='monitoring_application_disabled';d.activity.report.effective_monitoring={report_interval_seconds:7,basic_info_minutes:3};f.replies.push(response(200,d));await f.get('readActive').click();assert.match(f.get('activeNotice').textContent,/本次进程未启用监控参数应用/);assert.match(activeDetails(f),/7 秒/);
});

test('identity distinguishes a consistent fence from an unavailable revocation watermark', async () => {
  const f = await fixture({ integrity_ok:false, fence_ok:true, revocation_watermark_ok:false });
  assert.match(f.get('nodes').children[0].textContent, /一致性异常/);
  const metadata = f.get('metadata').children.map(el => el.textContent).join(' ');
  assert.match(metadata, /Fence 一致/);
  assert.match(metadata, /撤销水位 不一致或不可用/);
});
