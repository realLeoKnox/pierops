import { esc, reason } from "./common.js";
import { options, submit, table } from "./manage.js";
import { replaceRequest } from "./controls.js";

const done = "规则已登记。请重新预览并在“创建网络与下发计划”中下发计划，核对实际转发。";
export function planning(area, { signal, get, bind }, { net, url, members, rules }) {
  const plan = area.querySelector(".plan"),
    acl = area.querySelector(".acl");
  const ids = new Map(members.map((m) => [m.node_uuid, m]));
  const next = replaceRequest(signal);
  plan.innerHTML = `<div class="links"><button>预览网络计划</button><a href="/admin/dashboard?view=fabric-health&amp;network=${net.id}">查看网络健康</a></div><div class="preview"></div>`;
  const out = plan.querySelector(".preview");
  plan.querySelector("button").onclick = async () => {
    const scope = next();
    out.textContent = "正在核对网络版本…";
    try {
      const p = await get(url + "/plan", { signal: scope });
      if (scope.aborted) return;
      if (
        p.network_id !== net.id ||
        p.interface_name !== net.interface_name ||
        p.base_revision !== net.revision ||
        p.target_revision !== net.revision + 1 ||
        typeof p.ready !== "boolean" ||
        !/^[0-9a-f]{64}$/.test(p.plan_digest) ||
        !Array.isArray(p.nodes) ||
        p.nodes.some(
          (n) =>
            !ids.has(n.node_uuid) ||
            ids.get(n.node_uuid).role !== n.role ||
            ids.get(n.node_uuid).address !== n.address,
        ) ||
        new Set(p.nodes.map((n) => n.node_uuid)).size !== p.nodes.length ||
        (p.ready && (p.nodes.length !== members.length || p.errors?.length))
      )
        throw Object.assign(Error(), { status: 409 });
      out.innerHTML = `<h3>${p.ready ? "计划已就绪" : "计划尚未就绪"} · rev ${p.base_revision} → ${p.target_revision}</h3>
   <p>仅预览，未下发。应用前需在“创建网络与下发计划”中再次核对摘要。</p><code>${esc(p.plan_digest)}</code>
   ${[...(p.errors || []), ...(p.warnings || [])].map((w) => "<p class=warning>" + esc(w) + "</p>").join("")}
   ${table(
     ["节点", "角色", "地址", "Peer 数", "ACL 条数"],
     p.nodes.map((n) => [
       n.node_uuid,
       n.role,
       n.address,
       n.spec?.peers?.length ?? 0,
       n.spec?.acl_rules?.length ?? 0,
     ]),
   )}`;
    } catch (e) {
      if (!scope.aborted) out.textContent = reason(e);
    }
  };
  const choices = options(members.map((m) => [m.node_uuid, m.address + " · " + m.node_uuid]));
  acl.innerHTML = `<p>规则单向放行，其他流量默认拒绝。更改已有规则需分别添加和删除，两次提交独立生效。</p>
 ${members.length > 1 ? `<form><div class="links"><label>来源<select name="src">${choices}</select></label><label>目标<select name="dst">${choices}</select></label><label>协议<select name="protocol"><option>tcp</option><option>udp</option><option>icmp</option></select></label><input name="ports" placeholder="端口，用逗号分隔" required><input name="description" placeholder="规则说明"></div>${submit("添加放行规则", false)}</form>` : ""}
 ${rules.length ? `<form class="remove"><select aria-label="待删除规则" name="rule">${options(rules.map((r) => [r.id, "#" + r.id + " · " + r.src_node_uuid + " → " + r.dst_node_uuid + " · " + r.protocol + " " + (r.ports || "")]))}</select>${submit("删除规则", false)}</form>` : ""}`;
  if (members.length > 1) {
    const form = acl.querySelector("form"),
      f = form.elements;
    f.dst.selectedIndex = 1;
    f.protocol.onchange = () => {
      f.ports.disabled = f.protocol.value === "icmp";
      f.ports.value = "";
    };
    bind(form, ({ src, dst, protocol, ports, description }) => {
      if (!ids.has(src) || !ids.has(dst) || src === dst) throw Error("请选择两个不同成员");
      if (new TextEncoder().encode(description).length > 160) throw Error("说明不可超过 160 字节");
      const values = protocol === "icmp" ? [] : ports.split(",").map((v) => v.trim());
      if (values.length > 32 || values.some((v) => !/^\d+$/.test(v) || Number(v) < 1 || Number(v) > 65535))
        throw Error("请输入最多 32 个有效端口（1–65535）");
      const list = [...new Set(values.map(Number))].sort((a, b) => a - b);
      return {
        url: url + "/acls",
        body: { src_node_uuid: src, dst_node_uuid: dst, protocol, ports: list, description },
        confirm: net.name + " · 放行 " + src + " → " + dst + " · " + protocol + " " + list.join(","),
        verify: (r) =>
          r.network_id === net.id &&
          r.src_node_uuid === src &&
          r.dst_node_uuid === dst &&
          r.protocol === protocol &&
          (r.ports || "") === list.join(","),
        done,
      };
    });
  }
  if (rules.length)
    bind(acl.querySelector(".remove"), ({ rule }) => {
      const r = rules.find((r) => r.id === Number(rule));
      if (!r || !Number.isSafeInteger(r.id) || r.id <= 0) throw Error("无法确认规则编号");
      return {
        url: url + "/acls/" + r.id,
        method: "DELETE",
        body: {},
        confirm:
          net.name +
          " · 删除 #" +
          r.id +
          " · " +
          r.src_node_uuid +
          " → " +
          r.dst_node_uuid +
          " · " +
          r.protocol +
          " " +
          (r.ports || ""),
        verify: (result) => result.deleted === r.id,
        done,
      };
    });
}
