import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const source = ext => readFileSync(new URL('../hub/web/platform/fabric.' + ext, import.meta.url), 'utf8');
const uuid = '00000000-0000-4000-8000-000000000001';
const tick = () => new Promise(resolve => setImmediate(resolve));
const ok = data => ({ok:true, json:async () => ({status:'success', data})});

class Element {
  children = [];
  listeners = {};
  style = {};
  value = '';
  appendChild(child) { this.children.push(child); }
  replaceChildren() { this.children = []; }
  addEventListener(event, fn) { this.listeners[event] = fn; }
  click() { return this.listeners.click(); }
  showModal() { this.open = true; }
  close() { this.open = false; }
}

async function page({role = 'owner', write, plan, status} = {}) {
  const ids = new Map([...source('html').matchAll(/ id="([^"]+)"/g)].map(m => [m[1], new Element()]));
  const get = id => ids.get(id);
  const writes = [];
  const fetch = async (path, options) => {
    if (options.method) {
      writes.push({path, ...options});
      return write();
    }
    switch (path.split('/').pop()) {
      case 'summary': return ok({role, nodes:[{uuid, online:true, capabilities:['network.read']}]});
      case 'status': return ok(status || {node_uuid:uuid, planned_state:'configured', observed:{}});
      case 'networks': return ok([1, 2].map(id => ({id, name:'net'+id, revision:7, interface_name:'pf'+id})));
      case 'allocations': return ok([{node_uuid:uuid, role:'hub', address:'10.0.0.1'}]);
      case 'acls': case 'runs': return ok([]);
      case 'plan': return plan();
      default: throw Error(path);
    }
  };
  vm.runInNewContext(source('js'), {document:{getElementById:get, createElement:() => new Element()},
    URLSearchParams, location:{search:''}, fetch});
  await tick();
  assert.ok(get('statusBox').hidden, get('statusBox').textContent);
  assert.ok(!get('orchMsg').textContent, get('orchMsg').textContent);
  const action = label => get('memberRows').children[0].children[5].children.find(btn => btn.textContent === label).click();
  return {get, writes, action};
}

test('owner removal requires full UUID and sends one revision-bound DELETE', async () => {
  const {get, action, writes} = await page({write:() => ok({removed_uuid:uuid, address_quarantined:true, requires_plan_apply:true})});
  action('移除成员');
  assert.match(get('memberImpact').textContent, /核心节点/);
  get('memberConfirm').value = uuid.slice(0, 8);
  await get('memberSubmit').click();
  assert.equal(writes.length, 0);
  get('memberConfirm').value = uuid;
  get('memberOTP').value = '123456';
  await Promise.all([get('memberSubmit').click(), get('memberSubmit').click()]);
  assert.equal(writes.length, 1);
  assert.equal(writes[0].path, '/api/admin/fabric/networks/1/members/' + uuid);
  assert.equal(writes[0].method, 'DELETE');
  assert.deepEqual(JSON.parse(writes[0].body), {confirm_uuid:uuid, base_revision:7});
  assert.equal(writes[0].headers['X-2FA-Code'], '123456');
  assert.equal(get('memberOTP').value, '');
  assert.match(get('orchMsg').textContent, /重新预览/);
});

test('cancel clears inputs and rotation sends OTP only in header', async () => {
  const {get, action, writes} = await page({write:() => ok({interface:'pf1', public_key:'fixture'})});
  action('轮换密钥');
  get('memberOTP').value = '123456';
  get('memberConfirm').value = 'ROTATE';
  get('memberDialog').listeners.cancel();
  action('轮换密钥');
  assert.equal(get('memberOTP').value + get('memberConfirm').value, '');
  await get('memberSubmit').click();
  assert.equal(writes.length, 0);
  get('memberConfirm').value = 'ROTATE';
  get('memberOTP').value = '654321';
  await get('memberSubmit').click();
  assert.equal(writes[0].path, '/api/admin/fabric/nodes/' + uuid + '/rotate-key');
  assert.equal(writes[0].method, 'POST');
  assert.equal(writes[0].headers['X-2FA-Code'], '654321');
  assert.deepEqual(JSON.parse(writes[0].body), {interface:'pf1', network_id:1, confirm:'ROTATE'});
  assert.match(get('orchMsg').textContent, /已轮换/);
});

test('conflict is never retried and invalidates a ready plan', async () => {
  const {get, action, writes} = await page({
    plan:() => ok({network_id:1, ready:true, plan_digest:'digest', warnings:['FORWARD']}),
    write:() => ({ok:false, status:409, json:async () => ({message:'conflict'})})
  });
  await get('previewPlanBtn').click();
  assert.equal(get('planWarnings').textContent, 'FORWARD');
  assert.equal(get('applyPlanBtn').disabled, false);
  get('confirmDigestInput').value = 'digest';
  action('移除成员');
  get('memberConfirm').value = uuid;
  await get('memberSubmit').click();
  assert.match(get('orchMsg').textContent, /网络版本已变化/);
  assert.equal(get('confirmDigestInput').value, '');
  assert.ok(get('planBox').hidden);
  await get('applyPlanBtn').click();
  assert.equal(writes.length, 1);
});

test('switching networks discards late plan and closes review', async () => {
  let resolve;
  const {get, action, writes} = await page({plan:() => new Promise(r => { resolve = r; })});
  const pending = get('previewPlanBtn').click();
  action('移除成员');
  get('memberConfirm').value = uuid;
  get('netSelect').listeners.change({target:{value:'2'}});
  resolve(ok({network_id:1, ready:true, plan_digest:'old'}));
  await pending;
  await tick();
  assert.ok(!get('memberDialog').open);
  assert.ok(get('planBox').hidden && get('applyPlanBtn').disabled);
  await get('memberSubmit').click();
  assert.equal(writes.length, 0);
});

test('membership is separate from observed state and non-owners have no actions', async () => {
  const {get} = await page({role:'viewer'});
  assert.ok(get('orchCard').hidden);
  assert.equal(get('memberRows').children.length, 0);
  assert.equal(get('detailBadges').children[1].textContent, '已登记成员');
  const other = await page({status:{node_uuid:'other', planned_state:'configured'}});
  assert.equal(other.get('detailBadges').children[1].textContent, '成员状态未知');
});

test('rotation rejects missing verification and mismatched replies without retries', async () => {
  for (const [reply, message] of [
    [{ok:false, status:401, json:async () => ({})}, /验证未通过/],
    [ok({interface:'pf2', public_key:'fixture'}), /勿重复换钥/]
  ]) {
    const {get, action, writes} = await page({write:() => reply});
    action('轮换密钥');
    get('memberConfirm').value = 'ROTATE';
    await get('memberSubmit').click();
    assert.equal(writes.length, 1);
    assert.equal(writes[0].headers['X-2FA-Code'], undefined);
    assert.match(get('orchMsg').textContent, message);
  }
});

function inspection() {
  return {
    network_id:1, node_uuid:uuid, desired_revision:7, expected_fingerprint:'a'.repeat(64), expected_forwarding:true,
    observed:{interface:'pf1', committed_revision:6, fingerprint:'b'.repeat(64), forwarding:false,
      forward_policy:'drop', observed_at:'2026-12-17T10:00:00Z'},
    peers:[{fingerprint:'c'.repeat(64), expected:null, observed:['10.0.0.2/32'], state:'removed_key'}]
  };
}

test('member inspection separates key, peer, forwarding and revision differences', async () => {
  const {get,action,writes} = await page({write:() => ok(inspection())});
  await action('核对 Peer');
  assert.equal(writes.length, 1);
  assert.equal(writes[0].path, '/api/admin/fabric/networks/1/members/'+uuid+'/inspection');
  assert.deepEqual(JSON.parse(writes[0].body), {base_revision:7});
  assert.equal(get('inspectionDetails').hidden, false);
  assert.match(get('inspectionFacts').children[0].textContent, /Hub rev 7 · Helper rev 6/);
  assert.match(get('inspectionFacts').children[1].textContent, /不一致/);
  assert.match(get('inspectionForward').textContent, /实际关闭.*DROP/);
  assert.match(get('inspectionRows').children[0].children[3].textContent, /已移除公钥/);
});

test('wrong target, unavailable and late inspection never show old evidence', async () => {
  for (const response of [ok({...inspection(),node_uuid:'other'}), {ok:false,status:502,json:async()=>({})}]) {
    const {get,action} = await page({write:() => response});
    await action('核对 Peer');
    assert.ok(get('inspectionDetails').hidden);
    assert.match(get('inspectionNote').textContent,/未知/);
  }
  let finish;
  const {get,action} = await page({write:() => new Promise(resolve => { finish=resolve; })});
  const pending=action('核对 Peer');
  get('netSelect').listeners.change({target:{value:'2'}});
  finish(ok(inspection()));
  await pending;
  assert.ok(get('inspectionBox').hidden);
  assert.equal(get('inspectionRows').children.length,0);
});
