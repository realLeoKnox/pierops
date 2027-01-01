import { esc, reason } from "./common.js";
import { options, path, submit } from "./manage.js";
import { replaceRequest } from "./controls.js";
const reads = ["node.read", "file.read", "command.read", "docker.read", "network.read"];
const actions = [
  ...reads,
  "terminal.open",
  "file.write",
  "command.exec",
  "docker.write",
  "network.interface.write",
  "network.peer.write",
  "network.acl.write",
  "network.key.rotate",
];
const roles = ["viewer", "operator", "disabled"];
export async function access(root, { nodes, get, signal, bind }) {
  const base = "/api/admin/access/users";
  const users = await get(base);
  root.innerHTML = `<h2>节点级授权</h2><div class="links"><select aria-label="账户"><option value="">选择账户</option>${options(users.map((u) => [u.uuid, u.username + " · " + u.access_role]))}</select><button>新建受限账户</button></div><div class="editor"></div>`;
  const select = root.querySelector("select"),
    editor = root.querySelector(".editor");
  const next = replaceRequest(signal);
  root.querySelector("button").onclick = () => {
    select.value = "";
    edit(null);
  };
  select.onchange = () => edit(select.value);
  async function edit(id) {
    const scope = next();
    editor.replaceChildren();
    if (id === "") return;
    const user = users.find((u) => u.uuid === id);
    if (id && (!user || user.access_role === "owner")) {
      editor.textContent = "owner 账户不可修改";
      return;
    }
    try {
      editor.textContent = "读取策略…";
      const policy = id
        ? await get(base + "/" + path(id), { signal: scope })
        : { user: { access_role: "viewer" }, grants: [] };
      if (scope.aborted) return;
      if (
        (id && (policy.user.uuid !== id || !Number.isSafeInteger(policy.version) || policy.version < 1)) ||
        !roles.includes(policy.user.access_role) ||
        !Array.isArray(policy.grants)
      )
        throw Error();
      const key = (g) => g.client_uuid + " · " + g.action;
      const before = new Set(policy.grants.map(key));
      if (
        before.size !== policy.grants.length ||
        policy.grants.some((g) => !actions.includes(g.action) || !nodes.some((n) => n.uuid === g.client_uuid))
      ) {
        editor.textContent = "存在未知节点或动作，已阻止覆盖策略。";
        return;
      }
      editor.innerHTML = `<form>${id ? `<b>${esc(policy.user.username)} · 策略版本 ${policy.version}</b>` : '<div class="links"><input name="username" required placeholder="用户名" autocomplete="off"><input type="password" name="password" required placeholder="初始密码（12–72 字节）" autocomplete="new-password"></div>'}
   <div class="links"><label>角色　<select name="role">${options(roles.map((r) => [r, r]))}</select></label></div>
   <p>保存将完整替换策略。停用会移除全部授权并撤销会话。</p><div class="matrix"></div>
   <h3>待提交差异</h3><pre></pre>${submit(id ? "保存完整策略" : "创建账户")}</form>`;
      const form = editor.querySelector("form"),
        role = form.elements.role,
        matrix = form.querySelector(".matrix");
      role.value = policy.user.access_role;
      const boxes = [];
      for (const node of nodes) {
        const row = document.createElement("details");
        row.innerHTML = `<summary>${esc(node.name)} · ${esc(node.uuid)} <small></small></summary><div class="checks"></div>`;
        matrix.append(row);
        for (const action of actions) {
          const grant = { client_uuid: node.uuid, action };
          const label = document.createElement("label");
          label.innerHTML = '<input type="checkbox">' + action;
          row.lastChild.append(label);
          const input = label.firstChild;
          input.checked = before.has(key(grant));
          boxes.push({ grant, input });
        }
      }
      function diff() {
        const grants = [];
        for (const { input, grant } of boxes) {
          input.disabled =
            role.value === "disabled" || (role.value === "viewer" && !reads.includes(grant.action));
          if (input.disabled) input.checked = false;
          if (input.checked) grants.push(grant);
        }
        for (const row of matrix.children)
          row.querySelector("small").textContent =
            row.querySelectorAll("input:checked:enabled").length + " 项";
        const after = new Set(grants.map(key));
        const lines = [
          ...Array.from(before)
            .filter((k) => !after.has(k))
            .map((k) => "− " + k),
          ...Array.from(after)
            .filter((k) => !before.has(k))
            .map((k) => "+ " + k),
        ];
        const summary =
          (id ? policy.user.access_role : "新建") + " → " + role.value + " · " + grants.length + " 项授权";
        form.querySelector("pre").textContent = [summary, ...lines].join("\n");
        return { grants, summary };
      }
      form.onchange = diff;
      diff();
      bind(form, (fields) => {
        const { grants, summary } = diff();
        if (grants.length > 500) throw Error("授权数量超过 500 项");
        const body = { grants, role: role.value };
        if (id) body.expected_version = policy.version;
        else {
          const length = (s) => new TextEncoder().encode(s).length;
          if (
            !fields.username ||
            length(fields.username) > 50 ||
            length(fields.password) < 12 ||
            length(fields.password) > 72
          )
            throw Error("用户名应为 1–50 字节，密码应为 12–72 字节");
          body.username = fields.username;
          body.password = fields.password;
        }
        return {
          url: id ? base + "/" + path(id) : base,
          method: id ? "PUT" : "POST",
          body,
          confirm: "确认完整策略 · " + (id ? user.username + " · " + id : body.username) + "\n" + summary,
          verify: (r) => (id ? r.version === policy.version + 1 : !!r.uuid),
        };
      });
    } catch (e) {
      if (!scope.aborted) editor.textContent = reason(e);
    }
  }
}
