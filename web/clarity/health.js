import { networkID, pinNetwork } from "./network.js";
import { esc, time, fmt, reason } from "./common.js";
import { options, table, submit } from "./manage.js";
import { replaceRequest } from "./controls.js";

const base = "/api/admin/fabric";
const positive = (x) => Number.isSafeInteger(x) && x > 0;
const count = (x) => Number.isSafeInteger(x) && x >= 0;
const labels = {
  missing: "缺少 Peer",
  extra: "多余 Peer",
  removed_key: "残留旧密钥",
  allowed_ips_changed: "允许地址偏差",
  revision: "版本不同",
  key: "公钥不同",
  forwarding: "转发不符",
  forward_drop: "转发策略丢弃",
};
function checked(rows, id) {
  if (
    !Array.isArray(rows) ||
    rows.some((r) => r.network_id !== id || !positive(r.id)) ||
    new Set(rows.map((r) => r.id)).size !== rows.length
  )
    throw Error();
  return rows;
}
function validSnapshot(s, id) {
  return (
    s.network_id === id &&
    positive(s.id) &&
    positive(s.revision) &&
    count(s.members) &&
    count(s.samples) &&
    s.samples <= s.members
  );
}
function coverage(n) {
  const s = n.evidence;
  if (!s) return "无采样证据";
  if (!validSnapshot(s, n.network_id)) throw Error();
  if (s.revision !== n.revision || s.members !== n.members) return "旧版本采样";
  return "已采样 " + s.samples + " / " + s.members;
}
export async function health(root, ctx) {
  const { view, state, get, load } = ctx;
  const alerts = view === "alerts";
  const data = await get(base + "/overview");
  const rows = data.networks;
  if (
    !Array.isArray(rows) ||
    rows.some(
      (n) =>
        !positive(n.network_id) ||
        !positive(n.revision) ||
        !count(n.active) ||
        !count(n.unread) ||
        n.unread > n.active,
    ) ||
    new Set(rows.map((n) => n.network_id)).size !== rows.length
  )
    throw Error();
  if (!rows.length) {
    root.textContent = "暂无 Fabric 网络";
    return;
  }
  const net = rows.find((n) => n.network_id === (state.network ?? networkID() ?? rows[0].network_id));
  if (!net) {
    root.textContent = "指定网络不可用，请从节点总览重新选择。";
    return;
  }
  const id = net.network_id,
    url = base + "/networks/" + id;
  pinNetwork(id, ctx.signal);
  root.innerHTML = `<div class="links"><a href="/admin/dashboard?view=fabric&amp;network=${id}">网络拓扑</a><a href="/admin/dashboard?view=${alerts ? "fabric-health" : "alerts"}&amp;network=${id}">${alerts ? "巡检历史" : "告警中心"}</a></div>
 <p>统计于 ${time(data.as_of)} · 后台巡检${data.paused ? "已暂停" : "未暂停"} · 采样覆盖不代表端到端可达</p>
 <div class="grid health">${rows.map((n) => `<button aria-pressed="${n === net}"><b>${esc(n.name)} · rev ${n.revision}</b><span>${coverage(n)} · ${time(n.evidence?.created_at)}</span><span>未关闭 ${n.active} · 未确认 ${n.unread}</span><small>通知积压 ${fmt(n.queued)} · 投递异常 ${fmt(n.delivery_issues)}</small></button>`).join("")}</div>
 <h2>${esc(net.name)} · ${alerts ? "告警" : "巡检历史"}</h2><div class="history">读取中…</div>`;
  root.querySelectorAll(".health button").forEach(
    (b, i) =>
      (b.onclick = () => {
        state.network = rows[i].network_id;
        load();
      }),
  );
  const panel = root.querySelector(".history");
  if (!alerts) {
    const online = ctx.nodes.filter((n) => n.online === true).length;
    panel.insertAdjacentHTML(
      "beforebegin",
      `<p>打开页面时可见节点在线 ${online} / ${ctx.nodes.length} · 当前网络成员 ${fmt(net.members)} · 隧道可达性未知</p>`,
    );
  }
  try {
    if (alerts) await alertList(panel, ctx, url, id);
    else await history(panel, ctx, url, net);
  } catch (e) {
    panel.textContent = reason(e);
  }
}

async function history(panel, { get, signal }, url, net) {
  const [list, patrol] = await Promise.allSettled([get(url + "/snapshots"), get(url + "/patrol")]);
  if (signal.aborted) return;
  const id = net.network_id;
  panel.replaceChildren();
  if (
    patrol.status === "fulfilled" &&
    patrol.value.plan?.network_id === id &&
    patrol.value.runs?.every((r) => r.network_id === id)
  ) {
    const p = patrol.value;
    panel.innerHTML = `<details><summary>后台巡检 · 剩余 ${fmt(p.plan?.remaining)} 次${p.pending_closure ? " · 待收尾" : ""}</summary>${table(
      ["开始", "结束", "版本", "结果", "采样", "快照"],
      p.runs.map((r) => [
        time(r.started),
        time(r.finished),
        r.revision,
        r.outcome,
        r.samples + " / " + r.members,
        r.snapshot || "—",
      ]),
    )}</details>`;
  } else panel.textContent = "后台巡检记录不可用";
  if (list.status === "rejected") {
    panel.append(reason(list.reason));
    return;
  }
  const rows = checked(list.value, id);
  if (!rows.every((s) => validSnapshot(s, id))) throw Error();
  if (!rows.length) {
    panel.append("尚未保存快照");
    return;
  }
  const records = options(
    rows.map((s) => [
      s.id,
      "#" + s.id + " · rev " + s.revision + " · " + time(s.created_at) + " · " + s.samples + "/" + s.members,
    ]),
  );
  panel.insertAdjacentHTML(
    "beforeend",
    `<div class="links"><select aria-label="巡检快照">${records}</select><button>查看快照</button></div><div class="links"><select aria-label="对比快照">${records}</select><button>对比两次采样</button></div><div class="snapshot"></div>`,
  );
  const [a, b] = panel.querySelectorAll("select"),
    [inspect, compare] = panel.querySelectorAll("button"),
    out = panel.querySelector(".snapshot");
  const next = replaceRequest(signal);
  b.selectedIndex = rows.length > 1 ? 1 : 0;
  compare.disabled = rows.length === 1;
  a.onchange = b.onchange = () => {
    next();
    out.replaceChildren();
  };
  async function read(value, scope) {
    const row = rows.find((r) => r.id === Number(value));
    const s = await get(url + "/snapshots/" + row.id, { signal: scope });
    if (
      !validSnapshot(s, id) ||
      s.id !== row.id ||
      s.revision !== row.revision ||
      s.samples !== row.samples ||
      s.members !== row.members ||
      s.nodes?.length !== s.members ||
      s.nodes.some((n) => !n.uuid) ||
      s.nodes.filter((n) => n.sample).length !== s.samples ||
      new Set(s.nodes.map((n) => n.uuid)).size !== s.members
    )
      throw Object.assign(Error(), { status: 409 });
    return s;
  }
  function observation(n, revision) {
    if (!n) return "非成员";
    const s = n.sample;
    if (!s) return "未采样";
    const issues = Object.entries(s.peer_issues || {})
      .filter(([, v]) => v > 0)
      .map(([k, v]) => (labels[k] || k) + " × " + v);
    if (s.committed_revision !== revision) issues.push("版本不同");
    if (n.fingerprint && n.fingerprint !== s.fingerprint) issues.push("公钥不同");
    if (typeof s.forwarding === "boolean" && s.forwarding !== (n.role === "hub")) issues.push("转发不符");
    return [
      "rev " + s.committed_revision,
      time(s.observed_at),
      s.forward_policy || "转发未知",
      ...issues,
    ].join(" · ");
  }
  async function show(pair) {
    const scope = next();
    out.textContent = "读取快照…";
    if (pair && a.value === b.value) {
      out.textContent = "请选择两个不同的快照";
      return;
    }
    try {
      const data = await Promise.all(
        (pair ? [a.value, b.value] : [a.value]).map((value) => read(value, scope)),
      );
      if (scope.aborted) return;
      const ids = new Set(data.flatMap((s) => s.nodes.map((n) => n.uuid)));
      const cols = data.map((s) => new Map(s.nodes.map((n) => [n.uuid, n])));
      out.innerHTML = table(
        ["成员", ...data.map((s) => "#" + s.id + " · 期望 rev " + s.revision)],
        Array.from(ids, (uuid) => [
          uuid,
          ...cols.map((c, i) => {
            const n = c.get(uuid);
            return n ? [n.address, n.role, observation(n, data[i].revision)].join(" · ") : "非成员";
          }),
        ]),
      );
      const rules = data.map(
        (s) =>
          new Set((s.rules || []).map((r) => JSON.stringify([r.source, r.destination, r.protocol, r.ports]))),
      );
      const keys = new Set(rules.flatMap((r) => [...r]));
      out.insertAdjacentHTML(
        "beforeend",
        "<h3>快照中的访问规则</h3>" +
          table(
            ["来源", "目标", "协议", "端口", ...data.map((s) => "#" + s.id)],
            Array.from(keys, (key) => [
              ...JSON.parse(key),
              ...rules.map((r) => (r.has(key) ? "已配置" : "未配置")),
            ]),
          ),
      );
    } catch (e) {
      if (!scope.aborted) out.textContent = reason(e);
    }
  }
  inspect.onclick = () => show(false);
  compare.onclick = () => show(true);
}
async function alertList(panel, { get, bind }, url, id) {
  const rows = checked(await get(url + "/alerts"), id);
  if (!rows.every((a) => positive(a.last_snapshot) && a.node_uuid)) throw Error();
  panel.innerHTML =
    '<div class="links"><select aria-label="告警筛选"><option value="all">全部告警</option><option value="new">未确认</option><option value="ack">已确认未关闭</option><option value="closed">已关闭</option></select></div><p>确认只记录已知悉，故障是否关闭以新证据为准。</p><div></div>';
  const filter = panel.querySelector("select"),
    list = panel.lastElementChild;
  filter.onchange = () => {
    list.replaceChildren();
    for (const a of rows) {
      const status = a.closed_at ? "closed" : a.acknowledged_at ? "ack" : "new";
      if (filter.value !== "all" && filter.value !== status) continue;
      const row = document.createElement("details");
      row.innerHTML = `<summary>${esc(labels[a.kind] || a.kind)} · ${esc(a.node_uuid)} · ${{ new: "未确认", ack: "已确认未关闭", closed: "已关闭" }[status]}</summary>
   <p>快照 #${a.last_snapshot} · 首次 ${time(a.first_seen)} · 最近 ${time(a.last_seen)} · 命中 ${fmt(a.hits)} 次</p>
   <p>确认 ${time(a.acknowledged_at)} ${esc(a.acknowledged_by)} · 关闭 ${time(a.closed_at)} ${esc({ cleared: "已恢复", left: "成员退出", role_changed: "角色变化" }[a.closure] || a.closure)}</p>`;
      list.append(row);
      if (status === "new") {
        row.insertAdjacentHTML("beforeend", "<form>" + submit("确认已知悉", false) + "</form>");
        bind(row.querySelector("form"), () => ({
          url: url + "/alerts/" + a.id + "/ack",
          body: { last_snapshot: a.last_snapshot },
          confirm: "确认已知悉 " + a.node_uuid + " · " + a.kind + " · 快照 #" + a.last_snapshot,
          verify: (r) => r.acknowledged === true,
          done: "本次确认已登记，请核对最新告警状态。",
        }));
      }
    }
    if (!list.children.length) list.textContent = "暂无符合条件的告警";
  };
  filter.onchange();
}
