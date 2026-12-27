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

async function setup(handle, role = { role: "owner" }, source = script) {
  const el = {}, requests = [];
  const document = {
    createElement: () => new Element(),
    getElementById: id => el[id] ??= Object.assign(new Element(), { id }),
  };
  const fetch = async (url, opts) => {
    if (url.endsWith("/access/self")) return reply(role);
    if (url.endsWith("/client/list")) return reply([{ uuid: "a" }, { uuid: "b" }]);
    const req = { url, ...opts, ...JSON.parse(opts.body || "{}") };
    requests.push(req);
    return handle(req);
  };
  vm.runInNewContext(source, { document, fetch, setTimeout: setImmediate });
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
