import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const source = ext => readFileSync(new URL('../hub/web/platform/fabric.' + ext, import.meta.url), 'utf8');
// Exercise the same script order served by the Hub, including the lazy panels.
function embeddedScript() {
  const go = source('go');
  const files = new Map([...go.matchAll(/\/\/go:embed (fabric[\w-]*\.js)\s+var (\w+) string/g)]
    .map(([,file,name]) => [name,file]));
  const expression = go.match(/var fabricScript = \[\]byte\((.+)\)/)?.[1];
  assert.ok(expression);
  const names = expression.match(/\bfabric\w+/g);
  assert.deepEqual([...names].sort(), [...files.keys()].sort());
  return names.map(name => readFileSync(new URL('../hub/web/platform/' + files.get(name),import.meta.url),'utf8')).join('\n');
}
const bundle = embeddedScript();
const uuid = '00000000-0000-4000-8000-000000000001';
const tick = () => new Promise(resolve => setImmediate(resolve));
const ok = data => ({ok:true, json:async () => ({status:'success', data})});

class Element {
  children = [];
  hidden = false;
  listeners = {};
  style = {};
  value = '';
  appendChild(child) { this.children.push(child); }
  prepend(child) { this.children.unshift(child); }
  scrollIntoView() {}
  replaceChildren() { this.children = []; }
  addEventListener(event, fn) { this.listeners[event] = fn; }
  click() { return this.listeners.click(); }
  showModal() { this.open = true; }
  close() { this.open = false; }
}

const spoke = '00000000-0000-4000-8000-000000000002';
const readyStar = () => ok({network_id:1,base_revision:7,ready:true});

async function page({search = '', unavailable = false, role = 'owner', write, plan, status, read, star = false, timers = {setTimeout,clearTimeout}} = {}) {
  const ids = new Map([...source('html').matchAll(/ id="([^"]+)"/g)].map(m => [m[1], new Element()]));
  const get = id => ids.get(id);
  const writes = [];
  const fetch = async (path, options) => {
    if (options.method) {
      writes.push({path, ...options});
      return write(path,options);
    }
    const custom = read?.(path);
    if (custom !== undefined) return custom;
    switch (path.split('/').pop()) {
      case 'summary': return ok({role, nodes:[{uuid, online:true, modules:['fabric'], capabilities:['network.read']}]});
      case 'status': return ok(status || {node_uuid:uuid, planned_state:'configured', observed:{}});
      case 'networks': return ok([1, 2].map(id => ({id, name:'net'+id, revision:7, interface_name:'pf'+id})));
      case 'allocations': {
        const members = [{node_uuid:uuid,role:'hub',address:'10.0.0.1'}];
        if (star) members.push({node_uuid:spoke,role:'spoke',address:'10.0.0.2'});
        return ok(members);
      }
      case 'acls': case 'runs': return ok([]);
      case 'plan': return plan();
      default: throw Error(path);
    }
  };
  const doc = new Element();
  doc.getElementById = get;
  doc.createElement = () => new Element();
  get('overviewFilter').value = 'all';
  get('alertFilter').value = 'active';
  vm.runInNewContext(bundle, {document:doc, window:new Element(), AbortController, ...timers,
    URLSearchParams, location:{search}, fetch});
  await tick();
  assert.ok(get('statusBox').hidden, get('statusBox').textContent);
  if (unavailable) assert.match(get('orchMsg').textContent, /指定网络不可用/);
  else assert.ok(!get('orchMsg').textContent, get('orchMsg').textContent);
  const action = label => get('memberRows').children[0].children[5].children.find(btn => btn.textContent === label).click();
  return {get, writes, action, doc};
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

async function expand(get,id) {
  const panel = get(id);
  assert.equal(panel.hidden,false);
  panel.open = true;
  panel.listeners.toggle();
  await tick();
}

test('restored Hub pause blocks new grants and preserves stop controls',async () => {
  const {get,writes} = await page({read:path => {
    if (path.endsWith('/patrol')) return ok({paused:true, plan:{network_id:1,remaining:2},runs:[]});
    if (path.endsWith('/notices')) return ok({paused:true,policy:{network_id:1,enabled:false},channel:'fixture',records:[]});
  }});
  await expand(get,'scheduleBox');
  assert.equal(get('scheduleSetup').hidden,true);
  assert.equal(get('scheduleStop').hidden,false);
  assert.match(get('scheduleStatus').textContent,/暂停/);
  await expand(get,'noticeBox');
  assert.equal(get('noticeSwitch').hidden,true);
  assert.match(get('noticeStatus').textContent,/暂停/);
  assert.equal(writes.length,0);
});

test('notification authorization transmits the observed version and clears the code',async () => {
  const {get,writes} = await page({
    read:path => path.endsWith('/notices') ? ok({policy:{network_id:1,enabled:false,version:4},channel:'fixture',channel_revision:'rev-a',records:[]}) : undefined,
    write:() => ok({enabled:true})
  });
  await expand(get,'noticeBox');
  get('noticeOTP').value='654321';
  await get('noticeSwitch').click();
  assert.equal(get('noticeOTP').value,'');
  assert.equal(writes.length,1);
  assert.equal(writes[0].headers['X-2FA-Code'],'654321');
  assert.deepEqual(JSON.parse(writes[0].body),{enabled:true,version:4,channel:'fixture',channel_revision:'rev-a'});
});

test('late alert replies are discarded after a network switch',async () => {
  let respond;
  const {get} = await page({read:path => path.endsWith('/alerts') ? new Promise(resolve => {respond=resolve;}) : undefined});
  await expand(get,'alertBox');
  get('netSelect').listeners.change({target:{value:'2'}});
  await tick();
  respond(ok([{network_id:1,node_uuid:uuid,kind:'missing'}]));
  await tick();
  assert.equal(get('alertRows').children.length,0);
  assert.equal(get('alertBox').open,false);
});

test('overview groups incomplete coverage without requesting an inspection',async () => {
  const row = {name:'sample',revision:7,members:2,active:1,unread:1,remaining:0,notices:false,queued:0,delivery_issues:0};
  const {get,writes} = await page({read:path => path.endsWith('/overview') ? ok({
    as_of:'2026-12-20T12:00:00Z',networks:[
      {...row,network_id:1,evidence:{revision:7,members:2,samples:2}},
      {...row,network_id:2,evidence:{revision:6,members:2,samples:2}}
    ]
  }) : undefined});
  await expand(get,'overviewBox');
  assert.equal(get('overviewRows').children.length,2);
  get('overviewFilter').value='coverage';
  get('overviewFilter').listeners.change();
  assert.equal(get('overviewRows').children.length,1);
  assert.match(get('overviewRows').children[0].children[0].textContent,/#2/);
  assert.equal(writes.length,0);
});

test('foreground patrol stops when hidden and discards late inspection',async () => {
  const replies = [];
  const {get,doc,writes} = await page({star:true,plan:readyStar,
    write:() => new Promise(resolve => replies.push(resolve))});
  get('patrolInterval').value='5';
  get('patrolRounds').value='2';
  get('patrolStart').click();
  await tick();
  assert.equal(writes.length,2);
  for (const w of writes) assert.match(w.path,/inspection$/);
  doc.hidden=true;
  doc.listeners.visibilitychange();
  replies.forEach((resolve,i) => resolve(ok({...inspection(),node_uuid:i ? spoke : uuid})));
  await tick();
  assert.equal(writes.length,2);
  assert.equal(get('patrolStop').hidden,true);
  assert.match(get('patrolStatus').textContent,/停止/);
});

test('history refuses to infer peer removal from a missing observation',async () => {
  const older = {network_id:1,id:11,revision:7,members:1,samples:1};
  const newer = {...older,id:12,samples:0};
  const member = {uuid,role:'hub',address:'10.0.0.1',listen_port:51820,fingerprint:'a'.repeat(64)};
  const {get,writes} = await page({read:path => {
    if (path.endsWith('/snapshots')) return ok([newer,older]);
    if (path.endsWith('/snapshots/11')) return ok({...older,nodes:[{...member,sample:inspection().observed}],rules:[]});
    if (path.endsWith('/snapshots/12')) return ok({...newer,nodes:[member],rules:[]});
  }});
  await expand(get,'historyBox');
  get('historyFrom').value='11';
  get('historyTo').value='12';
  get('historyTo').listeners.change();
  await get('historyCompare').click();
  assert.equal(get('historyRows').children.length,1);
  assert.equal(get('historyRows').children[0].children[1].textContent,'无法判断实测变化');
  assert.match(get('historyStatus').textContent,/0 项变化/);
  assert.equal(writes.length,0);
});

test('background grants use current revision and never put the OTP into the plan',async () => {
  const {get,writes} = await page({
    star:true,
    read:path => path.endsWith('/patrol') ? ok({paused:false,plan:{network_id:1,remaining:0,version:9},runs:[]}) : undefined,
    write:() => ok({enabled:true})
  });
  await expand(get,'scheduleBox');
  get('scheduleMinutes').value='30';
  get('scheduleRounds').value='3';
  get('scheduleOTP').value='654321';
  await get('scheduleStart').click();
  assert.equal(get('scheduleOTP').value,'');
  assert.equal(writes.length,1);
  assert.equal(writes[0].headers['X-2FA-Code'],'654321');
  assert.deepEqual(JSON.parse(writes[0].body),{version:9,enabled:true,base_revision:7,minutes:30,rounds:3});
});

test('paused patrol distinguishes an expired lease from a finalized interruption',async () => {
  const {get,writes} = await page({read:path => path.endsWith('/patrol') ? ok({
    paused:true,pending_closure:'interrupted',plan:{network_id:1,remaining:1,running:8},
    runs:[{id:8,network_id:1,outcome:'running',revision:7,started:'2026-12-20T02:00:00Z'}]
  }) : undefined});
  await expand(get,'scheduleBox');
  assert.match(get('scheduleStatus').textContent,/暂停.*待标记中断/);
  assert.match(get('scheduleRuns').children[0].textContent,/待标记中断/);
  assert.equal(get('scheduleStop').hidden,false);
  assert.equal(writes.length,0);
});

test('patrol filter includes overdue plans even without a previous run',async () => {
  const row = {name:'sample',revision:7,members:1,active:0,unread:0,remaining:1,plan_revision:7,queued:0,delivery_issues:0};
  const {get,writes} = await page({read:path => path.endsWith('/overview') ? ok({
    as_of:'2026-12-20T12:00:00Z',networks:[
      {...row,network_id:1,pending_closure:'expired'}, {...row,network_id:2}
    ]
  }) : undefined});
  await expand(get,'overviewBox');
  get('overviewFilter').value='patrol';
  get('overviewFilter').listeners.change();
  assert.equal(get('overviewRows').children.length,1);
  assert.match(get('overviewRows').children[0].children[0].textContent,/#1/);
  assert.equal(writes.length,0);
});

test('paused notice history distinguishes stale delivery and queue records',async () => {
  const row = {network_id:1,created_at:'2026-12-20T02:00:00Z',opened:1,cleared:0};
  const {get,writes} = await page({read:path => path.endsWith('/notices') ? ok({
    paused:true,policy:{network_id:1,enabled:true},records:[
      {...row,snapshot:2,state:'sending',pending_closure:'unknown'},
      {...row,snapshot:1,state:'pending',pending_closure:'expired'}
    ]
  }) : undefined});
  await expand(get,'noticeBox');
  const rows = get('noticeRows').children;
  assert.match(rows[0].textContent,/结果未知，待关闭/);
  assert.match(rows[1].textContent,/排队已逾期，待关闭/);
  assert.equal(get('noticeSwitch').hidden,false);
  assert.equal(writes.length,0);
});

for (const hide of [false,true]) {
  test('sampled foreground patrol after first save: ' + (hide ? 'hide and return' : 'stay visible'),async () => {
    // Control just the five-minute interval. Request deadlines keep their real timers.
    const pending = new Set();
    const timers = {
      setTimeout(fn,ms) {
        if (ms !== 300000) return setTimeout(fn,ms);
        pending.add(fn);
        return fn;
      },
      clearTimeout(id) {
        if (!pending.delete(id)) clearTimeout(id);
      }
    };
    const snapshots = [];
    const {get,doc,writes} = await page({timers,star:true,plan:readyStar,
      read:path => path.endsWith('/snapshots') ? ok(snapshots) : undefined,
      write:path => {
        const id = snapshots.length + 1;
        if (path.endsWith('/inspection')) {
          const edge = path.includes(spoke);
          const ips = [edge ? '10.0.0.0/24' : '10.0.0.2/32'];
          return ok({...inspection(),node_uuid:edge ? spoke : uuid,sample_ref:(edge ? 'edge-' : 'core-') + id,
            peers:[{fingerprint:'c'.repeat(64),expected:ips,observed:ips,state:'match'}]});
        }
        if (!path.endsWith('/snapshots')) throw Error(path);
        const row = {network_id:1,id,revision:7,members:2,samples:2,created_at:new Date().toISOString()};
        snapshots.unshift(row);
        return ok(row);
      }
    });
    get('patrolInterval').value='5';
    get('patrolRounds').value='2';
    get('patrolStart').click();
    await tick();
    assert.equal(snapshots.length,1);
    assert.deepEqual(JSON.parse(writes[2].body).sample_refs,['core-1','edge-1']);
    assert.match(get('patrolStatus').textContent,/下一轮/);
    assert.equal(pending.size,1);
    if (hide) {
      doc.hidden=true;
      doc.listeners.visibilitychange();
      doc.hidden=false;
      doc.listeners.visibilitychange();
      assert.equal(pending.size,0);
      assert.match(get('patrolStatus').textContent,/停止/);
    }
    for (const fire of [...pending]) {
      pending.delete(fire);
      await fire();
    }
    await tick();
    assert.equal(pending.size,0);
    assert.equal(writes.length,hide ? 3 : 6);
    assert.equal(snapshots.length,hide ? 1 : 2);
    if (!hide) {
      assert.deepEqual(JSON.parse(writes[5].body).sample_refs,['core-2','edge-2']);
      assert.match(get('patrolStatus').textContent,/已完成 2 轮/);
    }
  });
}

test('one member blocks both starts but does not block revoking an existing plan',async () => {
  let remaining = 0;
  const {get,writes} = await page({
    read:path => path.endsWith('/patrol') ? ok({paused:false,plan:{network_id:1,remaining,version:4},runs:[]}) : undefined,
    write:() => { remaining=0; return ok({enabled:false}); }
  });
  assert.equal(get('patrolStart').disabled,true);
  assert.match(get('patrolStatus').textContent,/核心.*边缘/);
  await expand(get,'scheduleBox');
  assert.equal(get('scheduleSetup').hidden,true);
  await get('scheduleStart').click();
  assert.equal(writes.length,0);
  remaining=1;
  await get('scheduleRefresh').click();
  assert.equal(get('scheduleStop').hidden,false);
  await get('scheduleStop').click();
  assert.equal(writes.length,1);
  assert.equal(JSON.parse(writes[0].body).enabled,false);
});

test('foreground refuses an unready, mismatched or stale star before inspection',async () => {
  for (const preview of [{ready:false},{network_id:2},{base_revision:6}]) {
    const {get,writes} = await page({star:true,plan:() => ok({network_id:1,base_revision:7,ready:true,...preview})});
    get('patrolInterval').value='5';
    get('patrolRounds').value='2';
    get('patrolStart').click();
    await tick();
    assert.equal(writes.length,0);
    assert.match(get('patrolStatus').textContent,/未就绪|版本已变化/);
    assert.equal(get('patrolStart').disabled,false);
  }
});

test('hidden page ignores late star preview before first inspection',async () => {
  let resolvePlan;
  const {get,doc,writes} = await page({star:true,plan:() => new Promise(resolve => {resolvePlan=resolve;})});
  get('patrolInterval').value='5';
  get('patrolRounds').value='2';
  get('patrolStart').click();
  await tick();
  doc.hidden=true;
  doc.listeners.visibilitychange();
  resolvePlan(readyStar());
  await tick();
  assert.equal(writes.length,0);
  assert.match(get('patrolStatus').textContent,/停止/);
});

test('background activation explains a plan rejected by the Hub',async () => {
  const {get,writes} = await page({star:true,
    read:path => path.endsWith('/patrol') ? ok({paused:false,plan:{network_id:1,remaining:0,version:0},runs:[]}) : undefined,
    write:() => ({ok:false,status:422,json:async () => ({message:'not ready'})})
  });
  await expand(get,'scheduleBox');
  get('scheduleMinutes').value='15';
  get('scheduleRounds').value='1';
  await get('scheduleStart').click();
  assert.equal(writes.length,1);
  assert.match(get('scheduleStatus').textContent,/星型计划未就绪/);
  assert.equal(get('scheduleStop').hidden,true);
});

test('Fabric drops revoked selection and never probes nodes with only file grants', async () => {
  let allowed = true;
  const probes = [];
  const {get} = await page({role:'operator', read(path) {
    if (path.endsWith('/summary')) return ok({role:'operator',nodes:[
      {uuid,online:true,modules:allowed ? ['fabric'] : ['ops'],capabilities:['network.read']},
      {uuid:spoke,online:true,modules:['ops'],capabilities:['network.read']}
    ]});
    if (path.endsWith('/status')) probes.push(path);
  }});
  assert.deepEqual(probes,['/api/admin/fabric/nodes/' + uuid + '/status']);
  allowed = false;
  await get('refreshAllBtn').click();
  await get('refreshOneBtn').click();
  assert.equal(probes.length,1);
});

test('Fabric handoff keeps the requested network and rejects missing or duplicate IDs', async () => {
  const {get} = await page({search:'?network=2'});
  assert.equal(get('netSelect').value, '2');
  for (const search of ['?network=99','?network=1&network=2','?network=']) {
    const {get,writes} = await page({search,unavailable:true});
    assert.equal(get('netSelect').selectedIndex,-1);
    assert.equal(get('memberRows').children.length,0);
    assert.equal(writes.length,0);
  }
});
