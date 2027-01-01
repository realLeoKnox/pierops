import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';

const script = readFileSync(new URL('../hub/web/platform/access.js', import.meta.url), 'utf8');
const tick = () => new Promise(resolve => setImmediate(resolve));
const reply = data => ({ok:true, status:200, json:async()=>({status:'success',data})});
class Element {
  value = '';
  children = [];
  append(...items) { this.children.push(...items); }
  replaceChildren() { this.children = []; }
  addEventListener(name, action) { this[name] = action; }
  setAttribute() {}
}

async function page(policy) {
  const el = {}, writes = [];
  const document = {
    createElement: () => new Element(),
    getElementById: id => el[id] ??= Object.assign(new Element(), { tHead:new Element(), tBodies:[new Element()] }),
  };
  const fetch = async (url, options) => {
    if (options.method === 'PUT') {
      writes.push({url, body:JSON.parse(options.body), headers:options.headers});
      return {ok:false,status:409};
    }
    if (url.endsWith('/users')) return reply(['a','b'].map(uuid=>({uuid,username:uuid,access_role:'operator'})));
    if (url.endsWith('/list')) return reply([{uuid:'node-a'}]);
    if (url.endsWith('/audit')) return reply([]);
    return policy(url.split('/').pop());
  };
  vm.runInNewContext(script,{document,fetch,TextEncoder});
  await tick();
  const select = async id => { el.user.value=id; el.user.change(); await tick(); };
  return {el, writes, select, save:()=>el.policyForm.submit({preventDefault(){}})};
}
const snapshot = (uuid,version) => reply({user:{uuid,access_role:'viewer'},version,grants:[{client_uuid:'node-a',action:'node.read'}]});

test('policy conflict stops resubmission and requires a fresh version', async () => {
  let version = 3;
  const {el,writes,select,save} = await page(id=>snapshot(id,version));
  await select('a');
  assert.equal(el.role.value,'viewer');
  el.otp.value='123456';
  await save();
  assert.equal(writes[0].headers['X-2FA-Code'],'123456');
  assert.deepEqual(writes[0].body,{expected_version:3,role:'viewer',grants:[{client_uuid:'node-a',action:'node.read'}]});
  assert.equal(el.otp.value,'');
  assert.equal(el.save.disabled,true);
  assert.match(el.message.textContent,/重新加载/);
  await save();
  assert.equal(writes.length,1);
  version++;
  el.reload.click();
  await tick();
  await save();
  assert.equal(writes[1].body.expected_version,4);
  assert.ok(!('X-2FA-Code' in writes[1].headers));
});

test('policy version is bound to the selected account and ignores delayed reads',async()=>{
  let finish;
  const pending = new Promise(resolve=>{finish=resolve;});
  const {el,writes,select,save}=await page(id=>id==='a'?pending:snapshot(id,8));
  await select('a');
  assert.equal(el.save.disabled,true);
  await select('b');
  finish(snapshot('a',1));
  await tick();
  await save();
  assert.equal(writes.length,1);
  assert.match(writes[0].url,/users\/b$/);
  assert.equal(writes[0].body.expected_version,8);
});

test('unversioned or mismatched policy cannot replace grants',async()=>{
  const {el,writes,select,save}=await page(id=>id==='a'?snapshot(id,undefined):snapshot('a',7));
  for (const id of ['a','b']) {
    await select(id);
    assert.equal(el.save.disabled,true);
    await save();
  }
  assert.equal(writes.length,0);
});
