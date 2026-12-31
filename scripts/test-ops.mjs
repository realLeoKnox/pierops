import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";

const script = readFileSync(new URL("../hub/web/platform/ops.js", import.meta.url), "utf8");
const docker = readFileSync(new URL("../hub/web/platform/docker.js", import.meta.url), "utf8");
const tick = () => new Promise(resolve => setImmediate(resolve));
const reply = body => ({ ok: true, json: async () => body, text: async () => body });
function deferred() {
  let resolve;
  const promise = new Promise(r => { resolve = r; });
  return { promise, resolve };
}

class Element {
  value = "";
  textContent = "";
  children = [];
  dataset = {};
  style = {};
  classList = { add() {}, remove() {} };
  querySelectorAll() { return []; }
  hidden = true;
  get firstChild() { return this.children[0]; }
  appendChild(child) {
    this.children.push(child);
    if (this.id === "nodeSelect" && this.children.length === 1) this.value = child.value;
  }
  removeChild(child) { this.children.splice(this.children.indexOf(child), 1); }
  addEventListener(event, handler) { this[event] = handler; }
}

async function setup(handle, role = { role: "owner" }, source = script, search = "") {
  const el = {}, requests = [];
  const document = {
    createElement: () => new Element(),
    getElementById: id => el[id] ??= Object.assign(new Element(), { id }),
  };
  const fetch = async (url, opts) => {
    if (url.endsWith("/dashboard/summary") || url.endsWith("/access/capabilities")) {
      const nodes = ["a", "b"].map(uuid => {
        const actions = role.role === "owner" ?
          ["node.read","command.exec","command.read","file.read","file.write","docker.read","docker.write"] :
          role.grants.filter(g => g.client_uuid === uuid).map(g => g.action);
        const modules = [];
        if (actions.includes("file.read") || actions.includes("command.exec")) modules.push("ops");
        if (actions.includes("docker.read")) modules.push("docker");
        return {uuid, actions, modules};
      });
      return reply({status: "success", data: {role: role.role, nodes}});
    }
    const req = { url, ...opts, ...JSON.parse(opts.body || "{}") };
    requests.push(req);
    return handle(req);
  };
  vm.runInNewContext(source, { document, fetch, setTimeout: setImmediate, location: {search}, URLSearchParams });
  await tick();
  function select(uuid) { el.nodeSelect.value = uuid; el.nodeSelect.change(); }
  return { el, requests, select };
}

test("A-B-A selection rejects stale rows, clears drafts and keeps OTP off listing requests", async () => {
  const old = deferred();
  let calls = 0;
  const { el, requests, select } = await setup(() => ++calls === 1 ? old.promise : reply({ result: [{ name: "current" }] }));
  for (const key of ["cmdInput", "mkdirNameInput", "delPathInput", "delConfirmInput", "sensitiveCode"]) el[key].value = "old";
  select("b");
  select("a");
  old.resolve(reply({ result: [{ name: "stale" }] }));
  await tick();
  assert.equal(el.fileRows.firstChild.firstChild.textContent, "current");
  for (const key of ["cmdInput", "mkdirNameInput", "delPathInput", "delConfirmInput", "sensitiveCode"]) assert.equal(el[key].value, "");
  el.sensitiveCode.value = "123456";
  await el.listFilesBtn.click();
  assert.equal(el.sensitiveCode.value, "123456");
  assert.ok(requests.every(r => !("X-2FA-Code" in r.headers)));
});

test("stale preview and write cannot update a different node or reuse a code", async () => {
  const preview = deferred(), write = deferred();
  const { el, requests, select } = await setup(r => {
    if (r.method === "admin:fileList") return reply({ result: [{ name: "item" }] });
    if (r.method === "admin:fileMkdir") return write.promise;
    return preview.promise;
  });
  el.filePathInput.value = "/work";
  await el.listFilesBtn.click();
  el.fileRows.firstChild.click();
  el.mkdirNameInput.value = "new";
  el.sensitiveCode.value = "123456";
  const submitting = el.mkdirBtn.click();
  await el.mkdirBtn.click();
  assert.equal(el.sensitiveCode.value, "");
  const writes = requests.filter(r => r.method === "admin:fileMkdir");
  assert.equal(writes.length, 1);
  assert.equal(writes[0].headers["X-2FA-Code"], "123456");
  assert.ok(!writes[0].body.includes("123456"));
  select("b");
  el.sensitiveCode.value = "654321";
  preview.resolve(reply("previous node"));
  write.resolve(reply({ result: { created: true } }));
  await submitting;
  await tick();
  assert.equal(el.filePreviewPre.textContent, "");
  assert.equal(el.fileWriteStatus.textContent, "");
  assert.equal(el.sensitiveCode.value, "654321");
});

test("command result arriving after switch stays off the new node", async () => {
  const result = deferred();
  const { el, requests, select } = await setup(r => {
    if (r.method === "admin:fileList") return reply({ result: [] });
    if (r.url.endsWith("/exec")) return reply({ task_id: "task" });
    return result.promise;
  });
  el.cmdInput.value = "id";
  el.sensitiveCode.value = "123456";
  const running = el.runCmdBtn.click();
  await el.runCmdBtn.click();
  await tick();
  await tick();
  assert.equal(requests.filter(r => r.url.endsWith("/exec")).length, 1);
  assert.equal(el.sensitiveCode.value, "");
  assert.ok(requests.some(r => r.url.endsWith("/task/result/a")));
  select("b");
  result.resolve(reply({ finished_at: "done", exit_code: 0, result: "stale" }));
  await running;
  assert.equal(el.cmdOutput.textContent, "等待执行...");
});

test("exec-only operator sees the task id without polling restricted results", async () => {
  const { el, requests } = await setup(() => reply({ task_id: "task-1" }),
    { role: "operator", grants: [{ client_uuid: "a", action: "command.exec" }] });
  el.cmdInput.value = "id";
  await el.runCmdBtn.click();
  assert.equal(requests.length, 1);
  assert.match(el.cmdOutput.textContent, /无结果读取权限.*task-1/);
});

test("Docker selection ignores stale list, detail and action replies across nodes", async () => {
  const list = deferred(), inspect = deferred(), action = deferred();
  const { el, requests, select } = await setup(r => {
    if (r.url.endsWith("/info")) return reply({});
    if (r.url.includes("containers?")) {
      if (r.url.includes("/a/")) return list.promise;
      return reply([{ short_id: "first" }, { short_id: "second" }]);
    }
    if (r.method === "POST") return action.promise;
    if (r.url.endsWith("/first")) return inspect.promise;
    return reply({ id: "second" });
  }, { role: "owner" }, docker);
  select("b");
  await tick();
  list.resolve(reply([{ short_id: "old" }]));
  await tick();
  assert.equal(el.containerRows.children.length, 2);
  const oldRow = el.containerRows.firstChild;
  const pending = oldRow.click();
  el.sensitiveCode.value = "123456";
  el.confirmIdInput.value = "first";
  const write = el.restartBtn.click();
  el.confirmIdInput.value = "first";
  await el.restartBtn.click();
  assert.equal(el.sensitiveCode.value, "");
  assert.equal(requests.filter(r => r.method === "POST").length, 1);
  await el.containerRows.children[1].click();
  el.sensitiveCode.value = "654321";
  inspect.resolve(reply({ id: "first" }));
  action.resolve(reply({ status: "success", data: { id: "first", action: "restart", status: "ok" } }));
  await Promise.all([write, pending]);
  assert.equal(JSON.parse(el.inspectPre.textContent).id, "second");
  assert.equal(el.sensitiveCode.value, "654321");
  select("a");
  await tick();
  await oldRow.click();
  assert.equal(el.detailCard.hidden, true);
  assert.equal(el.sensitiveCode.value, "");
});

test("Docker rejects mismatched confirmations and accepts matching not_modified", async () => {
  let calls = 0;
  const { el } = await setup(r => {
    if (r.url.includes("containers?")) return reply([{ short_id: "fixture" }]);
    if (r.method === "POST") return reply({ status: "success", data: {
      id: ++calls === 1 ? "other" : "fixture", action: "stop", status: "not_modified",
    } });
    return reply({});
  }, { role: "owner" }, docker);
  await el.containerRows.firstChild.click();
  el.confirmIdInput.value = "fixture";
  await el.stopBtn.click();
  assert.match(el.writeStatus.textContent, /未确认/);
  el.confirmIdInput.value = "fixture";
  await el.stopBtn.click();
  assert.match(el.statusBox.textContent, /not_modified/);
});

test("dedicated grants select only matching nodes and never substitute a different deep link", async () => {
  const role = {role:"operator", grants:[{client_uuid:"a",action:"file.read"},{client_uuid:"b",action:"docker.read"}]};
  const respond = () => reply({result: []});
  for (const [source, id, other] of [[script,"a","b"],[docker,"b","a"]]) {
    const view = await setup(respond,role,source,"?node=" + id);
    assert.deepEqual(view.el.nodeSelect.children.map(c=>c.value),[id]);
    assert.ok(view.requests.length > 0);
    const denied = await setup(respond,role,source,"?node=" + other);
    assert.equal(denied.requests.length,0);
    assert.match(denied.el.statusBox.textContent,/范围/);
  }
});

test("dashboard ignores late owner scope and clears stale data after a failed refresh", async () => {
  const source = readFileSync(new URL("../hub/web/platform/dashboard.js",import.meta.url),"utf8");
  const el = {}, old = deferred();
  const document = {
    createElement: () => new Element(),
    getElementById: id => el[id] ??= Object.assign(new Element(), { id }),
  };
  const responses = [old.promise, reply({data:{role:"operator", modules:["ops"],
    nodes:[{uuid:"a",actions:["file.read"], modules:["ops"]}]}}),
    reply({data:{nodes:[{uuid:"a",actions:["file.read"],readiness:{"file.read":"key_mismatch"}}]}}),
    reply({data:{nodes:[{uuid:"b",actions:["file.read"],readiness:{"file.read":"ready"}}]}}),
    {ok:false,json:async()=>({})}];
  vm.runInNewContext(source, {document,window:new Element(),fetch:async()=>responses.shift()});
  await el.refreshBtn.click();
  old.resolve(reply({data:{role:"owner",modules:["access","identity"],hub_key_id:"old"}}));
  await tick();
  assert.equal(el.navAccess.hidden,true);
  assert.equal(el.navIdentity.hidden,true);
  assert.equal(el.navOps.hidden,false);
  assert.equal(el.kKey.textContent,"-");
  const cells = el.nodeRows.firstChild.children;
  assert.equal(cells[2].textContent,"未授予监控读取");
  assert.deepEqual(cells.at(-1).children.map(c=>c.href),["/api/admin/ops/ui?node=a"]);
  const [button, result] = cells.at(-2).children.slice(-2);
  await button.click();
  assert.match(result.textContent,/签名密钥不匹配/);
  await button.click();
  assert.match(result.textContent,/无法确认/);
  await el.refreshBtn.click();
  assert.equal(el.nodeRows.children.length,0);
  assert.equal(el.navOps.hidden,true);
});
