import { esc, time, reason } from "./common.js";
import { table, path, submit, options } from "./manage.js";
import { replaceRequest } from "./controls.js";
const issued = (r) =>
  !!r?.grant?.node_uuid && !!r.grant.grant_id && typeof r.token === "string" && r.token.length > 0;
const capabilities = [
  "monitoring",
  "file.read",
  "file.write",
  "terminal.open",
  "command.exec",
  "docker.read",
  "docker.write",
  "network.read",
  "network.interface.write",
  "network.key.rotate",
];

export async function enrollment(root, { get, bind }) {
  const base = "/api/admin/enrollment/grants";
  const data = await get(base);
  const grants = data.grants ?? [];
  const pending = grants.filter((g) => g.status === "pending");
  root.innerHTML = `<h2>首次注册 · ${data.pki_enabled === true ? "PKI 已启用" : "PKI 未启用"}</h2>
 <p>仅为新机器分配 UUID。已有节点请前往 <a href="/admin/dashboard?view=identity">机器身份</a> 创建迁移凭据。</p>
 ${
   data.pki_enabled === true
     ? `<form class="create"><div class="links"><label>节点名称<input name="node_name" required maxlength="128"></label><label>有效分钟<input type="number" min="1" max="1440" name="ttl" required value="15"></label></div>
 <details><summary>初始能力 · 默认仅监控</summary><div class="checks">${capabilities.map((c) => `<label><input type="checkbox" value="${c}" ${c === "monitoring" ? "checked" : ""}>${c}</label>`).join("")}</div></details>${submit("创建注册凭据")}</form>`
     : ""
 }
 <h3>注册记录 · ${grants.length}</h3><p>签发不代表已连接或可控制。请另行核对机器身份和通道状态。</p>
 ${table(
   ["节点", "UUID", "用途", "状态", "到期", "已签发序列号", "Grant"],
   grants.map((g) => [
     g.node_name,
     g.node_uuid,
     g.enrollment_purpose,
     g.status,
     time(g.expires_at),
     g.issued_certificate_serial,
     g.grant_id,
   ]),
 )}
 ${pending.length ? `<details><summary>撤销待使用凭据</summary><form class="revoke"><div class="links"><select name="id" aria-label="待撤销凭据">${options(pending.map((g) => [g.grant_id, g.node_name + " · " + g.grant_id]))}</select><input name="reason" required placeholder="撤销原因"></div>${submit("撤销凭据")}</form></details>` : ""}`;
  const create = root.querySelector(".create");
  if (create)
    bind(create, ({ node_name, ttl }) => {
      const caps = [...create.querySelectorAll("input:checked")].map((el) => el.value);
      if (!caps.length || !node_name) throw Error("请填写节点名称并选择初始能力");
      return {
        url: base,
        confirm: `注册 ${node_name} · ${ttl} 分钟\n${caps.join(", ")}`,
        body: {
          node_name,
          ttl_minutes: Number(ttl),
          allowed_initial_capabilities: caps,
          enrollment_purpose: "new_node",
        },
        verify: issued,
        credential: true,
        done: "已创建注册凭据，请通过安全渠道交给节点管理员。",
      };
    });
  if (pending.length)
    bind(root.querySelector(".revoke"), ({ id, reason }) => {
      if (!reason || !pending.some((g) => g.grant_id === id)) throw Error("请核对凭据和撤销原因");
      return {
        url: base + "/" + path(id) + "/revoke",
        body: { reason },
        confirm: "撤销 " + id + " · " + reason,
        verify: (r) => r.revoked === true && r.grant_id === id,
      };
    });
}

export async function identity(root, { get, state, signal, load, bind, clear }) {
  const base = "/api/admin/identity/nodes";
  const page = state.page ?? 0;
  const nodes = await get(base + "?page=" + page);
  if (!Array.isArray(nodes)) throw Error();
  root.innerHTML = `<div class="links"><button ${!page ? "disabled" : ""}>上一页</button>第 ${page + 1} 页<button ${nodes.length < 100 ? "disabled" : ""}>下一页</button></div>
 <div class="split"><div class="choices">${nodes.map((n) => `<button><b>${esc(n.name || n.node_uuid)}</b><small>${esc(n.auth_mode)} · ${n.integrity_ok ? "一致" : "待核对"}</small></button>`).join("") || "暂无节点"}</div><div class="machine">选择节点查看证书与变更记录</div></div>`;
  const [prev, next] = root.querySelectorAll(".links button");
  prev.onclick = () => {
    state.page = page - 1;
    load();
  };
  next.onclick = () => {
    state.page = page + 1;
    load();
  };
  const begin = replaceRequest(signal);
  const panel = root.querySelector(".machine");
  const buttons = root.querySelectorAll(".choices button");
  buttons.forEach(
    (button, i) =>
      (button.onclick = async () => {
        const scope = begin();
        clear();
        buttons.forEach((b) => b.setAttribute("aria-pressed", String(b === button)));
        const n = nodes[i],
          uuid = n.node_uuid,
          certs = n.certificates ?? [],
          grant = n.migration;
        const url = base + "/" + path(uuid);
        const actions = [];
        if (["legacy", "migration_pending"].includes(n.auth_mode) && grant?.status !== "pending")
          actions.push(["migration", "创建迁移 Grant（保留 UUID）"]);
        if (grant?.status === "pending") actions.push(["revoke-grant", "撤销迁移 Grant"]);
        if (n.auth_mode === "mtls_only") actions.push(["freeze", "冻结身份"]);
        if (n.auth_mode === "suspended") actions.push(["resume", "恢复身份"]);
        if (certs.length) actions.push(["revoke-cert", "撤销指定证书"]);
        if (!n.integrity_ok) actions.push(["reconcile", "按账本恢复限制"]);
        if (n.auth_mode !== "revoked") actions.push(["revoke-node", "永久撤销节点身份"]);
        panel.innerHTML = `<h2>${esc(n.name)}</h2><code>${esc(uuid)}</code>
   <p>${esc(n.auth_mode)} · Fence ${n.fence_ok ? "一致" : "未验证"} · 撤销水位${n.revocation_watermark_ok ? "一致" : "待核对"}</p>
   <p>当前通道 ${esc(n.connections?.join(", ") || "无连接")} · 最近续期 ${time(n.last_renewed_at)}</p>
   ${grant ? "<p>迁移 Grant · " + esc(grant.id) + " · " + esc(grant.status) + " · " + time(grant.expires_at) + "</p>" : ""}
   <h3>节点证书</h3>${certs.map((c) => `<details><summary>${c.serial === n.current_serial ? "当前登记 · " : ""}${esc(c.serial)} · ${esc(c.status)}</summary><p>签发 CA ${esc(c.issuing_ca_id)} · 指纹 ${esc(c.fingerprint)}</p><p>签发 ${time(c.issued_at)} · 生效 ${time(c.not_before)} · 到期 ${time(c.not_after)}</p></details>`).join("") || "暂无证书"}
   ${
     actions.length
       ? `<details><summary>迁移与身份管理</summary><form><select name="action" aria-label="身份操作"><option value="">请选择操作</option>${options(actions)}</select>
    <select name="serial" hidden aria-label="证书序列号">${options(certs.map((c) => [c.serial, c.serial]))}</select>
    <div class="links"><input name="check" placeholder="输入完整节点 UUID" required autocomplete="off"><input name="reason" placeholder="操作原因" maxlength="255" required></div>${submit("确认身份操作")}</form></details>`
       : ""
   }
    <h3>身份变更记录</h3><div class="trail">正在读取…</div>`;
        const form = panel.querySelector("form");
        if (form) {
          form.elements.namedItem("action").onchange = (e) => {
            form.elements.serial.hidden = e.target.value !== "revoke-cert";
            form.elements.check.value =
              form.elements.reason.value =
              form.querySelector("input[type=password]").value =
                "";
          };
          bind(form, ({ action, check, reason, serial }) => {
            const label = actions.find(([k]) => k === action)?.[1];
            if (!label || check !== uuid || !reason) throw Error("请核对操作、完整节点 UUID 和原因");
            const body = { action, confirm_uuid: uuid, reason };
            if (action === "revoke-cert") body.serial = serial;
            if (action === "revoke-grant") body.grant_id = grant.id;
            return {
              url: url + "/manage",
              body,
              confirm: [label, uuid, body.serial || body.grant_id, reason].filter(Boolean).join("\n"),
              credential: action === "migration",
              verify: (r) => action !== "migration" || (issued(r) && r.grant.node_uuid === uuid),
            };
          });
        }
        const trail = panel.querySelector(".trail");
        try {
          const a = await get(url + "/audits", { signal: scope });
          if (scope.aborted) return;
          const rows = ["machine", "pki", "enrollment"].flatMap((k) => (a[k] ?? []).map((e) => ({ e, k })));
          if (rows.some(({ e }) => e.node_uuid && e.node_uuid !== uuid)) throw Error();
          const items = rows
            .sort((a, b) => Date.parse(b.e.created_at) - Date.parse(a.e.created_at))
            .map(({ e, k }) => [time(e.created_at), k, e.actor, e.event || e.event_type, e.outcome]);
          trail.innerHTML = table(["时间", "来源", "主体", "事件", "结果"], items);
        } catch (e) {
          if (!scope.aborted) trail.textContent = reason(e);
        }
      }),
  );
}
