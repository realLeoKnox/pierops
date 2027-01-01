import { networkID, pinNetwork } from "./network.js";
import { esc, reason, time } from "./common.js";
import { options, path, submit, table } from "./manage.js";
import { planning } from "./planning.js";
import { replaceRequest } from "./controls.js";

const base = "/api/admin/fabric";
const done = "登记已更新。请在“创建网络与下发计划”中重新预览并下发计划，逐节点核对。";
function observation(root, nodes, selected, { get, signal }) {
  if (!nodes.length) return;
  const ids = nodes.map((n) => [n.uuid, (n.name || "节点") + " · " + n.uuid]);
  root.innerHTML = `<h3>节点观测</h3><div class="links"><select aria-label="观测节点">${options(ids)}</select><button>读取节点状态</button></div><p></p>`;
  const select = root.querySelector("select"),
    output = root.querySelector("p"),
    next = replaceRequest(signal);
  if (selected) select.value = selected;
  select.onchange = () => {
    next();
    output.textContent = "";
  };
  root.querySelector("button").onclick = async () => {
    const scope = next(),
      uuid = select.value;
    output.textContent = "正在读取…";
    try {
      const s = await get(base + "/nodes/" + path(uuid) + "/status", { signal: scope });
      if (scope.aborted) return;
      if (s.node_uuid !== uuid) throw Error();
      output.textContent = `计划 ${s.planned_state || "未知"} · 观测 ${s.observed?.status || "未知"} · ${time(s.observed?.observed_at)} · ${s.planned_note || "登记不代表内核收敛"}`;
    } catch (e) {
      if (!scope.aborted) output.textContent = reason(e);
    }
  };
}

export async function fabric(root, ctx) {
  const { owner, nodes, selected, state, get, load, bind } = ctx;
  root.innerHTML = '<div class="net"></div><div class="observe"></div>';
  observation(root.querySelector(".observe"), nodes, selected, ctx);
  if (!owner) return;
  const area = root.querySelector(".net"),
    nets = await get(base + "/networks");
  if (!Array.isArray(nets)) throw Error();
  if (!nets.length) {
    area.textContent = "暂无网络，请在“创建网络与下发计划”中创建。";
    return;
  }
  const net = nets.find((n) => n.id === (state.id ?? networkID() ?? nets[0].id));
  if (!net) {
    area.textContent = "指定网络不可用，请从节点总览重新选择。";
    return;
  }
  if (!Number.isSafeInteger(net.id) || net.id < 1 || !Number.isSafeInteger(net.revision)) throw Error();
  pinNetwork(net.id, ctx.signal);
  const url = base + "/networks/" + net.id;
  const [members, rules] = await Promise.all([get(url + "/allocations"), get(url + "/acls")]);
  // The individual list endpoints do not share a transaction.
  const check = await get(base + "/networks");
  if (!check.some((n) => n.id === net.id && n.revision === net.revision))
    throw Object.assign(Error(), { status: 409 });
  if (
    !Array.isArray(members) ||
    !Array.isArray(rules) ||
    [...members, ...rules].some((m) => m.network_id !== net.id) ||
    new Set(members.map((m) => m.node_uuid)).size !== members.length
  )
    throw Error();
  const names = new Map(nodes.map((n) => [n.uuid, n.name]));
  const available = nodes.filter((n) => !members.some((m) => m.node_uuid === n.uuid));
  const hubs = members.filter((m) => m.role === "hub");
  const card = (m) =>
    `<button data-member="${esc(m.node_uuid)}"><small>${m.role === "hub" ? "核心" : "成员"} · ${m.public_key ? "已登记密钥" : "待登记密钥"}</small><b>${esc(names.get(m.node_uuid) || m.node_uuid)}</b><code>${esc(m.address)}</code></button>`;
  area.innerHTML = `<div class="links"><select aria-label="网络">${options(nets.map((n) => [n.id, n.name + " · " + n.cidr]))}</select><span>${esc(net.interface_name)} · rev ${net.revision} · ${members.length} 个成员</span></div>
 <p>星型期望拓扑 · 连线仅表示成员关系，不代表 ACL 放行或实测可达。</p>
 <div class="topology"><div>${hubs.length === 1 ? card(hubs[0]) : "<b>核心数量异常，无法建立星型关系</b>"}</div>
 <div class="branches ${hubs.length === 1 ? "linked" : ""}">${members
   .filter((m) => hubs.length !== 1 || m !== hubs[0])
   .map(card)
   .join("")}</div></div>
 <div class="member"></div>
 ${available.length ? `<details><summary>添加成员</summary><form class="allocate"><div class="links"><select aria-label="新成员" name="uuid">${options(available.map((n) => [n.uuid, (n.name || n.uuid) + " · " + n.uuid]))}</select><input name="ip" placeholder="指定 IPv4（留空自动分配）"></div>${submit("分配地址")}</form></details>` : ""}
 <div class="plan"></div><details><summary>访问规则 · ${rules.length}</summary>${table(
   ["编号", "来源", "目标", "协议", "端口", "说明"],
   rules.map((r) => [r.id, r.src_node_uuid, r.dst_node_uuid, r.protocol, r.ports, r.description]),
 )}<div class="acl"></div></details>`;
  planning(area, ctx, { net, url, members, rules });
  const picker = area.querySelector("select");
  picker.value = net.id;
  picker.onchange = () => {
    state.id = Number(picker.value);
    load();
  };
  const allocate = area.querySelector(".allocate");
  if (allocate)
    bind(allocate, ({ uuid, ip }) => {
      if (!available.some((n) => n.uuid === uuid)) throw Error("节点已变化，请重新读取。");
      return {
        url: url + "/allocate",
        confirm: net.name + " · 为 " + uuid + " 分配 " + (ip || "自动地址"),
        body: { node_uuid: uuid, preferred_ip: ip },
        verify: (r) => r.network_id === net.id && r.node_uuid === uuid && !!r.address,
        done,
      };
    });
  const panel = area.querySelector(".member");
  for (const button of area.querySelectorAll("[data-member]"))
    button.onclick = () => {
      const uuid = button.dataset.member,
        m = members.find((item) => item.node_uuid === uuid);
      const endpoint = url + "/members/" + path(uuid);
      for (const b of area.querySelectorAll("[data-member]"))
        b.setAttribute("aria-pressed", String(b === button));
      panel.innerHTML = `<h3>${esc(m.address)} · ${esc(uuid)}</h3><p>公钥　${esc(m.public_key || "未登记")}</p>
  <form><div class="links"><select aria-label="成员角色" name="role"><option value="hub">核心</option><option value="spoke">成员</option></select>
  <label>监听端口<input name="port" type="number" required min="1" max="65535" value="${esc(m.listen_port)}"></label>
  <input name="endpoint" placeholder="端点 host:port" value="${esc(m.endpoint)}"></div>${submit("保存成员配置")}</form>
  ${m.public_key ? "" : '<form class="generate">' + submit("在节点生成或登记公钥") + "</form>"}
  <details><summary>轮换密钥或移除成员</summary><p>轮换会立即改变本地密钥。移除会隔离地址并清理相关规则，仍需处理离线节点。</p>
  <form><div class="links"><select name="action" aria-label="成员操作"><option value="remove">移除 · 输入完整 UUID</option><option value="rotate">换钥 · 输入 ROTATE</option></select><input name="check" required placeholder="输入确认内容" autocomplete="off"></div>${submit("确认成员操作")}</form></details>`;
      const edit = panel.querySelector("form"),
        danger = panel.querySelector("details form");
      const generate = panel.querySelector(".generate");
      if (generate)
        bind(generate, () => ({
          url: base + "/nodes/" + path(uuid) + "/keygen",
          body: { interface: net.interface_name, network_id: net.id },
          confirm: net.name + " · " + uuid + " · 在节点生成或读取现有公钥",
          verify: (r) => r.interface === net.interface_name && !!r.public_key,
          done,
        }));
      edit.elements.role.value = m.role;
      bind(edit, ({ role, port, endpoint: ep }) => ({
        url: endpoint,
        method: "PUT",
        body: { role, listen_port: Number(port), endpoint: ep },
        confirm: `${net.name} · ${uuid} → ${role} · ${port} · ${ep}`,
        verify: (r) => r.node_uuid === uuid && r.network_id === net.id && r.role === role,
        done,
      }));
      danger.elements.namedItem("action").onchange = () => {
        danger.elements.check.value = "";
        danger.querySelector("input[type=password]").value = "";
      };
      bind(danger, ({ action, check }) => {
        const remove = action === "remove";
        if (check !== (remove ? uuid : "ROTATE")) throw Error("确认内容不匹配");
        return {
          url: remove ? endpoint : base + "/nodes/" + path(uuid) + "/rotate-key",
          method: remove ? "DELETE" : "POST",
          confirm: net.name + " · " + uuid + (remove ? " · 移除并隔离地址" : " · 立即轮换密钥"),
          body: remove
            ? { confirm_uuid: uuid, base_revision: net.revision }
            : { interface: net.interface_name, network_id: net.id, confirm: "ROTATE" },
          verify: (r) =>
            remove
              ? r.removed_uuid === uuid && r.address_quarantined === true && r.requires_plan_apply === true
              : r.interface === net.interface_name && !!r.public_key,
          done,
        };
      });
    };
}
