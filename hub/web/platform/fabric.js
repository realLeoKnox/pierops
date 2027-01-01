'use strict';

const byId = id => document.getElementById(id);

let summaryNodes = [];
let observations = new Map(); // uuid -> { state: 'unknown'|'loading'|'ok'|'error', data?, error? }
let selectedUUID = '';
let fabricNetworks = [];
let selectedNetID = 0;
function networkTarget(networks, selected, query) {
  const ids = new URLSearchParams(query).getAll('network');
  if (!selected && !ids.length) return networks[0]?.id || 0;
  if (!selected && ids.length !== 1) return 0;
  return networks.find(n => String(n.id) === String(selected || ids[0]))?.id || 0;
}
let lastPreviewPlan = null;
let isOwnerAccount = false;
let historyPanel, patrolPanel, schedulePanel, overviewPanel;

function el(tag, text, cls) {
  const n = document.createElement(tag);
  if (text !== undefined && text !== null) n.textContent = String(text);
  if (cls) n.className = cls;
  return n;
}

function setStatus(msg, isErr) {
  const box = byId('statusBox');
  if (!msg) {
    box.hidden = true;
    return;
  }
  box.hidden = false;
  box.className = isErr ? 'card err' : 'card muted';
  box.textContent = msg;
}

async function apiGet(path, signal) {
  const res = await fetch(path, { credentials: 'same-origin', signal });
  const body = await res.json().catch(() => ({}));
  if (!res.ok || body.status === 'error') {
    const err = new Error(body.message || body.error || ('HTTP ' + res.status));
    err.status = res.status;
    throw err;
  }
  return body.status === 'success' ? body.data : body;
}

async function apiSend(path, method, payload, otp, signal) {
  if (!path.endsWith('/inspection') && !path.endsWith('/snapshots') && !path.endsWith('/ack')) clearInspection();
  const res = await fetch(path, {
    method, signal,
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', ...(otp ? { 'X-2FA-Code': otp } : {}) },
    body: JSON.stringify(payload || {}),
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok || body.status === 'error') {
    const err = new Error(body.message || body.error || ('HTTP ' + res.status));
    err.status = res.status;
    err.data = body.data;
    throw err;
  }
  return body.status === 'success' ? body.data : body;
}

function fmtBytes(n) {
  const v = Number(n || 0);
  if (v <= 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let idx = 0, cur = v;
  while (cur >= 1024 && idx < units.length - 1) { cur /= 1024; idx++; }
  return cur.toFixed(cur >= 100 || idx === 0 ? 0 : 1) + ' ' + units[idx];
}

function fmtTime(iso) {
  if (!iso) return '-';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString();
}

function fmtHandshake(unixSec, ageSec) {
  if (!unixSec || unixSec <= 0) {
    return { label: '尚未握手（空闲/未建连）', cls: 'pill' };
  }
  const age = typeof ageSec === 'number' ? ageSec : Math.max(0, Math.floor(Date.now() / 1000) - unixSec);
  if (age < 180) {
    return { label: `活跃（${age}s 前）`, cls: 'pill ok' };
  }
  if (age < 3600) {
    return { label: `空闲（${Math.floor(age / 60)}m 前）`, cls: 'pill info' };
  }
  const hrs = Math.floor(age / 3600);
  return { label: `较久未握手（${hrs}h 前）`, cls: 'pill warn' };
}

function plannedBadge(obs) {
  const state = obs?.state === 'ok' ? obs.data?.planned_state : null;
  const badge = el('span', state === 'configured' ? '已登记成员' :
    state === 'unconfigured' ? '无成员分配' : '成员状态未知', 'pill');
  badge.title = obs?.data?.planned_note || '成员登记不代表接口已生效';
  return badge;
}

function observedStatusBadge(obs) {
  if (!obs || obs.state === 'unknown') {
    return { label: '未知（未查询）', cls: 'pill' };
  }
  if (obs.state === 'loading') {
    return { label: '查询中...', cls: 'pill info' };
  }
  if (obs.state === 'error') {
    return { label: '未知（查询失败）', cls: 'pill warn' };
  }
  const st = obs.data && obs.data.observed ? obs.data.observed.status : '';
  switch (st) {
    case 'available':
      return { label: '实际：已发现 WG 接口', cls: 'pill ok' };
    case 'no_interfaces':
      return { label: '实际：无活动接口', cls: 'pill info' };
    case 'not_installed':
      return { label: '实际：未安装 wg', cls: 'pill warn' };
    case 'permission_denied':
      return { label: '实际：无读取权限', cls: 'pill warn' };
    case 'unsupported':
      return { label: '实际：平台不支持', cls: 'pill' };
    default:
      return { label: '未知（' + (st || 'error') + '）', cls: 'pill warn' };
  }
}

function renderSummaryStats() {
  byId('kNodes').textContent = String(summaryNodes.length);
  byId('kOnline').textContent = String(summaryNodes.filter(n => n.online).length);
  let ifaces = 0, peers = 0;
  for (const obs of observations.values()) {
    if (obs.state === 'ok' && obs.data && obs.data.observed) {
      ifaces += Number(obs.data.observed.interface_count || 0);
      peers += Number(obs.data.observed.peer_count || 0);
    }
  }
  byId('kIfaces').textContent = String(ifaces);
  byId('kPeers').textContent = String(peers);
}

function renderTable() {
  renderSummaryStats();
  const tbody = byId('nodeRows');
  tbody.replaceChildren();
  if (!summaryNodes.length) {
    const tr = document.createElement('tr');
    const td = el('td', '当前账户没有可见节点。', 'muted');
    td.colSpan = 8;
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }

  for (const n of summaryNodes) {
    const obs = observations.get(n.uuid) || { state: 'unknown' };
    const hasCap = Array.isArray(n.capabilities) && n.capabilities.includes('network.read');

    const tr = document.createElement('tr');
    tr.className = 'selectable' + (n.uuid === selectedUUID ? ' selected' : '');
    tr.addEventListener('click', () => {
      selectedUUID = n.uuid;
      renderTable();
      renderDetail();
    });

    const tdName = document.createElement('td');
    tdName.appendChild(el('strong', n.name || n.uuid));
    tdName.appendChild(document.createElement('br'));
    tdName.appendChild(el('span', `${n.os || '-'} · ${n.arch || '-'}`, 'muted'));
    tr.appendChild(tdName);

    const tdOnline = document.createElement('td');
    tdOnline.appendChild(el('span', n.online ? '在线' : '离线', n.online ? 'pill ok' : 'pill off'));
    tr.appendChild(tdOnline);

    const tdCap = document.createElement('td');
    tdCap.appendChild(el('span', hasCap ? '已启用' : '未启用', hasCap ? 'pill ok' : 'pill'));
    tr.appendChild(tdCap);

    const tdPlan = document.createElement('td');
    tdPlan.appendChild(plannedBadge(obs));
    tr.appendChild(tdPlan);

    const tdObs = document.createElement('td');
    const badge = observedStatusBadge(obs);
    tdObs.appendChild(el('span', badge.label, badge.cls));
    tr.appendChild(tdObs);

    const tdCount = document.createElement('td');
    if (obs.state === 'ok' && obs.data && obs.data.observed) {
      tdCount.textContent = `${obs.data.observed.interface_count || 0} / ${obs.data.observed.peer_count || 0}`;
    } else {
      tdCount.textContent = '-';
      tdCount.className = 'muted';
    }
    tr.appendChild(tdCount);

    const tdTime = document.createElement('td');
    tdTime.className = 'muted';
    if (obs.state === 'ok' && obs.data && obs.data.observed) {
      tdTime.textContent = fmtTime(obs.data.observed.observed_at);
    } else {
      tdTime.textContent = '-';
    }
    tr.appendChild(tdTime);

    const tdAct = document.createElement('td');
    const btn = el('button', '观测', '');
    btn.type = 'button';
    btn.addEventListener('click', ev => {
      ev.stopPropagation();
      selectedUUID = n.uuid;
      probeNode(n.uuid);
    });
    tdAct.appendChild(btn);
    tr.appendChild(tdAct);

    tbody.appendChild(tr);
  }
}

function renderDetail() {
  const card = byId('detailCard');
  const node = summaryNodes.find(n => n.uuid === selectedUUID);
  if (!node) {
    card.hidden = true;
    return;
  }
  card.hidden = false;
  byId('detailTitle').textContent = `节点详情 · ${node.name || node.uuid} (${node.uuid.slice(0, 8)})`;

  const obs = observations.get(node.uuid) || { state: 'unknown' };
  const badges = byId('detailBadges');
  badges.replaceChildren();
  badges.appendChild(el('span', node.online ? 'Agent 在线' : 'Agent 离线', node.online ? 'pill ok' : 'pill off'));
  badges.appendChild(plannedBadge(obs));
  const ob = observedStatusBadge(obs);
  badges.appendChild(el('span', ob.label, ob.cls));

  const noteBox = byId('detailNote');
  const ifaceList = byId('ifaceList');
  ifaceList.replaceChildren();

  if (obs.state === 'unknown') {
    noteBox.hidden = false;
    noteBox.className = 'note muted';
    noteBox.textContent = '尚未对该节点发起只读发现查询。点击右上角“重新观测该节点”发起查询。';
    return;
  }
  if (obs.state === 'loading') {
    noteBox.hidden = false;
    noteBox.className = 'note muted';
    noteBox.textContent = '正在通过 Ed25519 票据向 Agent 查询只读 WireGuard 状态...';
    return;
  }
  if (obs.state === 'error') {
    noteBox.hidden = false;
    noteBox.className = 'note err';
    noteBox.textContent = '观测失败（状态未知）：' + (obs.error || '未知错误');
    return;
  }

  const report = obs.data && obs.data.observed ? obs.data.observed : {};
  const metaParts = [
    `观测时间：${fmtTime(report.observed_at)}`,
    `平台：${report.platform || '-'}`,
    `内核模块：${report.kernel_module_loaded ? '已加载' : '未检测到'}`,
    `wg 命令：${report.wg_binary_found ? '已找到' : '未找到'}`,
    `模式：${report.managed ? '已接管' : '只读观察（未接管）'}`,
  ];
  noteBox.hidden = false;
  noteBox.className = 'note muted';
  noteBox.textContent = metaParts.join(' · ') + (report.note ? (' — ' + report.note) : '');

  const ifaces = Array.isArray(report.interfaces) ? report.interfaces : [];
  if (!ifaces.length) {
    ifaceList.appendChild(el('p', report.status === 'no_interfaces' ? '当前未发现活动 WireGuard 接口。' : '无可用接口观测数据。', 'muted'));
    return;
  }

  for (const iface of ifaces) {
    const box = document.createElement('div');
    box.className = 'iface-card';

    const head = document.createElement('div');
    head.className = 'row';
    head.style.justifyContent = 'space-between';
    const left = document.createElement('div');
    left.className = 'row';
    left.appendChild(el('strong', iface.name || 'wg?'));
    left.appendChild(el('span', `监听端口：${iface.listen_port || '随机/未设置'}`, 'pill'));
    if (iface.fwmark) left.appendChild(el('span', `fwmark：${iface.fwmark}`, 'pill'));
    if (Array.isArray(iface.addresses) && iface.addresses.length) {
      left.appendChild(el('span', `地址：${iface.addresses.join(', ')}`, 'pill info'));
    }
    head.appendChild(left);
    head.appendChild(el('span', `Peer 数：${iface.peer_count || 0}`, 'muted'));
    box.appendChild(head);

    const pubRow = el('div', `本地公钥：${iface.public_key || '(无)'}（私钥仅留存本机，不读取/不回传）`, 'mono muted');
    pubRow.style.margin = '6px 0 10px';
    box.appendChild(pubRow);

    const peers = Array.isArray(iface.peers) ? iface.peers : [];
    if (!peers.length) {
      box.appendChild(el('div', '该接口当前无已配置 Peer。', 'muted'));
    } else {
      const wrap = document.createElement('div');
      wrap.style.overflowX = 'auto';
      const tbl = document.createElement('table');
      const thead = document.createElement('thead');
      const htr = document.createElement('tr');
      ['Peer 公钥', 'PSK', '端点', 'AllowedIPs', '握手新鲜度', '流量 (RX / TX)', 'Keepalive'].forEach(h => htr.appendChild(el('th', h)));
      thead.appendChild(htr);
      tbl.appendChild(thead);

      const tbody = document.createElement('tbody');
      for (const p of peers) {
        const ptr = document.createElement('tr');
        ptr.appendChild(el('td', p.public_key || '-', 'mono'));
        ptr.appendChild(el('td', p.preshared_key_set ? '已设置' : '未设置', 'muted'));
        ptr.appendChild(el('td', p.endpoint || '-', 'mono'));
        ptr.appendChild(el('td', Array.isArray(p.allowed_ips) && p.allowed_ips.length ? p.allowed_ips.join(', ') : '-', 'mono'));
        const hsCell = document.createElement('td');
        const hs = fmtHandshake(p.latest_handshake_unix, p.handshake_age_sec);
        hsCell.appendChild(el('span', hs.label, hs.cls));
        ptr.appendChild(hsCell);
        ptr.appendChild(el('td', `${fmtBytes(p.rx_bytes)} / ${fmtBytes(p.tx_bytes)}`, 'mono'));
        ptr.appendChild(el('td', p.persistent_keepalive_sec > 0 ? `${p.persistent_keepalive_sec}s` : 'off', 'muted'));
        tbody.appendChild(ptr);
      }
      tbl.appendChild(tbody);
      wrap.appendChild(tbl);
      box.appendChild(wrap);
    }

    ifaceList.appendChild(box);
  }
}

async function probeNode(uuid) {
  const pending = { state: 'loading' };
  observations.set(uuid, pending);
  renderTable();
  if (selectedUUID === uuid) renderDetail();
  try {
    const data = await apiGet(`/api/admin/fabric/nodes/${encodeURIComponent(uuid)}/status`);
    if (observations.get(uuid) !== pending) return;
    if (data?.node_uuid !== uuid) throw new Error('响应节点不匹配');
    observations.set(uuid, { state: 'ok', data });
  } catch (e) {
    if (observations.get(uuid) !== pending) return;
    observations.set(uuid, { state: 'error', error: e.message || String(e) });
  }
  renderTable();
  if (selectedUUID === uuid) renderDetail();
}

async function probeAllReadyNodes() {
  const targets = summaryNodes.filter(n => n.online && Array.isArray(n.capabilities) && n.capabilities.includes('network.read'));
  await Promise.all(targets.map(n => probeNode(n.uuid)));
}

function setOrchMsg(msg, isErr) {
  const box = byId('orchMsg');
  if (!msg) {
    box.hidden = true;
    return;
  }
  box.hidden = false;
  box.className = isErr ? 'note err' : 'note muted';
  box.textContent = msg;
}

function nodeLabel(uuid) {
  const found = summaryNodes.find(n => n.uuid === uuid);
  return found ? `${found.name || uuid} (${uuid.slice(0, 8)})` : uuid;
}

let networkEpoch = 0;
let previewEpoch = 0;
let review = null;
let submitting = false;

function clearPreview() {
  previewEpoch++;
  lastPreviewPlan = null;
  byId('planBox').hidden = true;
  byId('applyPlanBtn').disabled = true;
  byId('confirmDigestInput').value = '';
}

function closeReview() {
  review = null;
  byId('memberOTP').value = '';
  byId('memberConfirm').value = '';
  if (byId('memberDialog').open) byId('memberDialog').close();
}

let inspectionEpoch = 0;
function clearInspection(patrol = false) {
  if (!patrol) patrolPanel?.interrupt();
  topology.clearSamples();
  clearBatch();
  clearDetail();
}

function clearDetail() {
  inspectionEpoch++;
  byId('inspectionBox').hidden = true;
  byId('inspectionDetails').hidden = true;
  byId('inspectionRows').replaceChildren();
  byId('inspectionFacts').replaceChildren();
}

function inspectionLabel(key) {
  const label = el('span', key.slice(0, 16) + '…', 'mono');
  label.title = key;
  return label;
}

async function inspectMember(net, member, epoch) {
  if (!isOwnerAccount || submitting || epoch !== networkEpoch || net.id !== selectedNetID) return;
  clearInspection();
  const current = inspectionEpoch;
  const uuid = member.node_uuid;
  byId('inspectionTitle').textContent = '受管接口核对 · ' + nodeLabel(uuid) + ' · ' + net.interface_name;
  const note = byId('inspectionNote');
  note.textContent = '正在请求 Helper 只读观测…';
  byId('inspectionBox').hidden = false;
  try {
    const data = await readInspection(net, uuid);
    if (current !== inspectionEpoch) return;
    // Keep individual differences visible even when the sample cannot be
    // classified as a whole (e.g. only an unexpected peer was reported).
    let summary;
    try {
      summary = summarizeInspection(net, data);
    } catch {
      summary = {state:'unknown', flags:['incomplete']};
    }
    topology.samples(net, [{uuid, data, summary}]);
    showInspection(net, data);
  } catch (err) {
    if (current !== inspectionEpoch) return;
    clearDetail();
    if ([401,403,404,409].includes(err.status)) topology.reset();
    else topology.samples(net, [{uuid, summary:{state:'unknown', flags:['unavailable']}}]);
    byId('inspectionBox').hidden = false;
    note.textContent = err.status === 409 ? '版本已变化，请刷新网络后重新核对。' :
      '观测未知。请核对计划是否就绪、节点在线状态、时钟、network.read、Helper 版本和 allow_inspection 设置。';
  }
}

async function readInspection(net, uuid, signal) {
  const data = await apiSend('/api/admin/fabric/networks/' + net.id + '/members/' +
    encodeURIComponent(uuid) + '/inspection', 'POST', {base_revision: net.revision}, undefined, signal);
  const obs = data.observed;
  if (data.network_id !== net.id || data.node_uuid !== uuid || obs?.interface !== net.interface_name ||
      data.desired_revision !== net.revision || !Array.isArray(data.peers) || !data.peers.length ||
      !obs.fingerprint || !data.expected_fingerprint || !obs.committed_revision || !obs.observed_at) throw Error();
  return data;
}

function showInspection(net, data) {
  clearDetail();
  byId('inspectionBox').hidden = false;
  byId('inspectionTitle').textContent = '受管接口核对 · ' + nodeLabel(data.node_uuid) + ' · ' + net.interface_name;
  const note = byId('inspectionNote');
  const obs = data.observed;
  const facts = byId('inspectionFacts');
  const sameRevision = obs.committed_revision === net.revision;
  facts.appendChild(el('span', 'Hub rev ' + net.revision + ' · Helper rev ' + obs.committed_revision,
    sameRevision ? 'pill ok' : 'pill warn'));
  const sameKey = obs.fingerprint === data.expected_fingerprint;
  facts.appendChild(el('span', sameKey ? '本机公钥一致' : '本机公钥不一致', sameKey ? 'pill ok' : 'pill warn'));
  if (!sameKey) {
    facts.appendChild(el('span', '期望'));
    facts.appendChild(inspectionLabel(data.expected_fingerprint));
    facts.appendChild(el('span', '实际'));
    facts.appendChild(inspectionLabel(obs.fingerprint));
  }
  const fwd = byId('inspectionForward');
  const known = typeof obs.forwarding === 'boolean';
  const drop = data.expected_forwarding && obs.forward_policy === 'drop';
  fwd.className = !known || obs.forwarding !== data.expected_forwarding || drop ? 'err' : 'muted';
  fwd.textContent = '接口转发 · 期望' + (data.expected_forwarding ? '开启' : '关闭') +
    ' / 实际' + (known ? (obs.forwarding ? '开启' : '关闭') : '未知') +
    ' · nft ip filter FORWARD 默认策略 ' + ({drop:'DROP',accept:'ACCEPT'}[obs.forward_policy] || '未知') +
    (drop ? '，请核对宿主放行规则。默认策略无法单独判定连通性。' : '');
  for (const peer of data.peers) {
    const row = el('tr');
    const key = el('td');
    key.appendChild(inspectionLabel(peer.fingerprint));
    row.appendChild(key);
    for (const ips of [peer.expected, peer.observed]) {
      row.appendChild(el('td', ips ? (ips.join(', ') || '空集合') : '无此 Peer', 'mono'));
    }
    row.appendChild(el('td', peerStates[peer.state] || '未知', peer.state === 'match' ? 'muted' : 'err'));
    byId('inspectionRows').appendChild(row);
  }
  note.textContent = '观测于 ' + fmtTime(obs.observed_at) + ' · 指纹悬停查看完整值';
  byId('inspectionDetails').hidden = false;
}

// Keep exactly one batch in memory. A revision change invalidates the whole
// sample, including any member detail opened from it.
let batch = null;

function clearBatch() {
  batch?.controller.abort();
  batch = null;
  byId('batchBox').hidden = true;
  byId('batchExport').disabled = true;
  byId('batchRows').replaceChildren();
  byId('batchFilter').checked = false;
  byId('batchStart').disabled = !byId('batchStart').onclick;
}

function stopBatch(message) {
  clearInspection();
  setOrchMsg(message, true);
}

byId('batchStop').addEventListener('click', () => {
  if (batch && !batch.finished) stopBatch('已停止核对并清除本批结果。已派发的只读请求可能仍会完成。');
});

byId('batchFilter').addEventListener('change', () => {
  for (const item of batch?.items || []) {
    item.row.hidden = byId('batchFilter').checked && item.summary?.state === 'aligned';
  }
});

const peerStates = {
  match: '一致', missing: '缺少 Peer', extra: '多余 Peer',
  removed_key: '多余 Peer · 命中已移除公钥', allowed_ips_changed: 'AllowedIPs 不一致'
};

function summarizeInspection(net, data) {
  const obs = data.observed;
  const fingerprint = value => typeof value === 'string' && /^[0-9a-f]{64}$/.test(value);
  if (!fingerprint(obs.fingerprint) || !fingerprint(data.expected_fingerprint) ||
      !Number.isSafeInteger(obs.committed_revision) || obs.committed_revision < 1 ||
      typeof data.expected_forwarding !== 'boolean' || !Number.isFinite(Date.parse(obs.observed_at))) throw Error();

  const counts = {match:0, missing:0, extra:0, removed_key:0, allowed_ips_changed:0};
  const seen = new Set();
  for (const peer of data.peers) {
    if (!fingerprint(peer.fingerprint) || seen.has(peer.fingerprint) ||
        typeof peer.state !== 'string' || !Object.hasOwn(counts, peer.state)) throw Error();
    const expected = peer.state !== 'extra' && peer.state !== 'removed_key';
    const observed = peer.state !== 'missing';
    const validList = ips => Array.isArray(ips) && ips.every(ip => typeof ip === 'string' && ip.length);
    if ((expected ? !validList(peer.expected) || !peer.expected.length : peer.expected != null) ||
        (observed ? !validList(peer.observed) : peer.observed != null)) throw Error();
    if (expected && observed) {
      const same = peer.expected.length === peer.observed.length &&
        peer.expected.every((ip, i) => ip === peer.observed[i]);
      if (same !== (peer.state === 'match')) throw Error();
    }
    seen.add(peer.fingerprint);
    counts[peer.state]++;
  }
  if (counts.match + counts.missing + counts.allowed_ips_changed === 0) throw Error();
  const flags = [];
  if (obs.committed_revision !== net.revision) flags.push('revision');
  if (obs.fingerprint !== data.expected_fingerprint) flags.push('key');
  if (typeof obs.forwarding === 'boolean' && obs.forwarding !== data.expected_forwarding) flags.push('forwarding');
  const drift = flags.length > 0 || counts.match !== data.peers.length;
  if (typeof obs.forwarding !== 'boolean') flags.push('forwarding_unknown');
  if (data.expected_forwarding) {
    if (obs.forward_policy === 'drop') flags.push('forward_drop');
    else if (obs.forward_policy !== 'accept') flags.push('policy_unknown');
  }
  return {
    state: drift ? 'drift' : flags.length ? 'review' : 'aligned',
    observed_at: new Date(obs.observed_at).toISOString(),
    committed_revision: obs.committed_revision, counts, flags
  };
}

const inspectionStates = {aligned:'核对项一致', drift:'有差异', review:'待核实', unknown:'未知'};
const inspectionTones = {aligned:'ok', drift:'off', review:'warn', unknown:'warn'};

function inspectionNotes(summary) {
  const reasons = {
    revision:'版本不同', key:'本机公钥不同', forwarding:'接口转发不同',
    forwarding_unknown:'接口转发未知', forward_drop:'宿主默认 DROP', policy_unknown:'宿主策略未知',
    incomplete:'采样信息不完整，请查看详情', unavailable:'未取得有效观测', timeout:'观测超时'
  };
  const notes = summary.flags.map(flag => reasons[flag]);
  for (const [state, count] of Object.entries(summary.counts || {})) {
    if (state !== 'match' && count) notes.push(peerStates[state] + ' × ' + count);
  }
  return notes;
}

function displayBatchRow(run, item, data) {
  const {summary, row} = item;
  const notes = inspectionNotes(summary);
  row.replaceChildren();
  row.appendChild(el('td', item.label));
  row.appendChild(el('td', summary.observed_at ? fmtTime(summary.observed_at) : '—'));
  row.appendChild(el('td', summary.committed_revision || '—'));
  const status = el('td');
  status.appendChild(el('span', inspectionStates[summary.state], 'pill ' + inspectionTones[summary.state]));
  row.appendChild(status);
  row.appendChild(el('td', notes.join(' · ') || '—'));
  const action = el('td');
  if (data) {
    const view = el('button', '查看');
    view.type = 'button';
    view.addEventListener('click', () => {
      if (batch !== run) return;
      showInspection(run.net, data);
      byId('inspectionBox').scrollIntoView({block:'nearest'});
    });
    action.appendChild(view);
  }
  row.appendChild(action);
  row.hidden = byId('batchFilter').checked && summary.state === 'aligned';
}

function reportProgress(run) {
  const {aligned, drift, review, unknown} = run.totals;
  const done = aligned + drift + review + unknown;
  byId('batchProgress').value = done;
  const phase = run.finished ? '采样结束' : done === run.items.length ? '正在复核网络版本' : '正在采样';
  byId('batchStatus').textContent = phase + ' ' + done + '/' + run.items.length +
    ' · 核对项一致 ' + aligned + ' · 有差异 ' + drift + ' · 待核实 ' + review + ' · 未知 ' + unknown;
}

async function inspectNetwork(net, members, epoch, patrol = false) {
  if (!isOwnerAccount || submitting || epoch !== networkEpoch || net.id !== selectedNetID ||
      !members.length || (batch && !batch.finished)) return;
  if (!Number.isSafeInteger(net.revision) || net.revision < 1 ||
      members.some(m => !m.node_uuid) || new Set(members.map(m => m.node_uuid)).size !== members.length) {
    stopBatch('网络版本或成员列表无效，请刷新后重试。');
    return;
  }
  clearInspection(patrol);
  setOrchMsg('', false);
  const run = {
    patrol,
    net, controller:new AbortController(), started:new Date().toISOString(),
    totals:{aligned:0, drift:0, review:0, unknown:0},
    items:members.map((m, i) => ({
      uuid:m.node_uuid, label:'#' + (i+1) + ' · ' + nodeLabel(m.node_uuid), row:el('tr')
    }))
  };
  batch = run;
  byId('batchStart').disabled = true;
  byId('batchStop').hidden = false;
  byId('batchBox').hidden = false;
  byId('batchTitle').textContent = net.name + ' · rev ' + net.revision + ' · 全网 Peer 核对';
  byId('batchProgress').max = run.items.length;
  for (const item of run.items) {
    const cell = el('td', item.label + ' · 等待采样', 'muted');
    cell.colSpan = 6;
    item.row.appendChild(cell);
    byId('batchRows').appendChild(item.row);
  }
  reportProgress(run);
  let cursor = 0;
  async function withDeadline(request) {
    const controller = new AbortController();
    const abort = () => controller.abort();
    const parent = run.controller.signal;
    parent.addEventListener('abort', abort, {once:true});
    const timer = setTimeout(abort, 30000);
    try {
      return await request(controller.signal);
    } finally {
      clearTimeout(timer);
      parent.removeEventListener('abort', abort);
    }
  }
  async function worker() {
    while (batch === run && cursor < run.items.length) {
      const item = run.items[cursor++];
      let data;
      try {
        const response = await withDeadline(signal => readInspection(net, item.uuid, signal));
        if (batch !== run) return;
        item.summary = summarizeInspection(net, response);
        data = response;
      } catch (err) {
        if (batch !== run) return;
        if ([401,403,404,409].includes(err.status)) {
          topology.reset();
          stopBatch('账号权限、网络成员或版本已变化，本批结果已清除，请刷新后重试。');
          return;
        }
        item.summary = {state:'unknown', flags:[err.name === 'AbortError' ? 'timeout' : 'unavailable']};
      }
      item.data = data;
      run.totals[item.summary.state]++;
      displayBatchRow(run, item, data);
      reportProgress(run);
    }
  }
  try {
    await Promise.all(Array.from({length:Math.min(3,run.items.length)}, worker));
    if (batch !== run) return;
    const networks = await withDeadline(signal => apiGet('/api/admin/fabric/networks', signal));
    if (batch !== run) return;
    if (!networks.some(n => n.id === net.id && n.revision === net.revision && n.interface_name === net.interface_name)) {
      throw Error();
    }
    run.finished = new Date().toISOString();
    topology.samples(net, run.items);
    reportProgress(run);
    byId('batchStop').hidden = true;
    byId('batchExport').disabled = false;
    byId('batchStart').disabled = false;
    return run;
  } catch {
    if (batch === run) {
      topology.reset();
      stopBatch('未能完成核对或确认网络版本，本批结果已清除，请刷新后重试。');
    }
  }
}

byId('batchExport').addEventListener('click', () => {
  if (!isOwnerAccount || !batch?.finished || batch.net.id !== selectedNetID) return;
  // Export derived fields only. Never serialize the network, member, or RPC response.
  const report = {
    schema:'pierops.fabric.summary.v1', scope:'member_samples_only',
    started_at:batch.started, finished_at:batch.finished, desired_revision:batch.net.revision,
    totals:batch.totals, members:batch.items.map((item, i) => ({index:i+1, ...item.summary}))
  };
  const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], {type:'application/json'}));
  const link = el('a');
  link.href = url;
  link.download = 'fabric-summary-' + batch.finished.replace(/[:.]/g, '-') + '.json';
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
});

// Priority is the suggested review order, never a verdict about reachability.
// A node can support several findings, but counts only once toward coverage.
const diagnostics = (() => {
  const panel = byId('diagnostics');
  const list = byId('diagnosticList');
  const filter = byId('diagnosticFilter');
  const search = byId('diagnosticSearch');
  const coverage = byId('diagnosticCoverage');
  const catalog = [
    ['removed_key', 'peer', '优先核对', '内核仍有已移除公钥',
      '对照移除审计和完整指纹，核实幸存节点的实际 Peer、AllowedIPs 与 ACL。退役节点需单独处置，确认前暂停扩大变更。'],
    ['extra', 'peer', '优先核对', '存在计划外 Peer',
      '核对完整指纹和轮换记录。历史移除记录可能没有指纹，不能据此认定此 Peer 的来源。'],
    ['allowed_ips_changed', 'peer', '优先核对', 'AllowedIPs 与期望不符',
      '比对两侧前缀，优先排除范围扩大或旧地址残留，再核对路由和 ACL。'],
    ['key', 'config', '优先核对', '本机公钥与登记不符',
      '先核实接口实际公钥、节点本地密钥和最近换钥记录。若仅登记失败，按公钥同步流程恢复，避免再次换钥。'],
    ['missing', 'peer', '配置差异', '缺少期望 Peer',
      '检查对端公钥及双方最后提交的计划，核对缺失的指纹。握手空闲不能解释 Peer 条目缺失。'],
    ['revision', 'config', '配置差异', 'Hub 与 Helper 版本不同',
      '核对最近计划的目标版本、提交结果与回滚记录。若 Helper 版本更高，先核实数据库恢复历史。'],
    ['forwarding', 'forward', '配置差异', '接口转发开关与角色不符',
      '核对成员角色及受管接口的 IPv4 forwarding。仅检查受管接口，不要直接打开宿主全局转发。'],
    ['hub', 'config', '配置待补', '核心数量异常',
      '星型网络需要唯一核心。先确认目标节点及可达端点，再重新预览计划。'],
    ['spoke', 'config', '配置待补', '缺少边缘成员',
      '星型计划需要至少一个边缘成员。若正在退役网络，单独核对剩余核心的实际 Peer 和路由。'],
    ['endpoint', 'config', '配置待补', '核心未配置端点',
      '核实边缘节点可访问的核心地址与监听端口。'],
    ['unregistered', 'config', '配置待补', '成员未登记公钥',
      '确认节点和接口归属后检查本机公钥登记。已有密钥时应核对并同步，勿直接轮换。'],
    ['acl', 'config', '需复核', 'ACL 记录无法映射到拓扑',
      '核对规则所属网络、源和目标成员及协议。拓扑不展示这些记录，请以规则表为准。'],
    ['forward_drop', 'forward', '需复核', '核心宿主 FORWARD 默认 DROP',
      '检查宿主是否已有明确放行规则，并核验允许与拒绝路径。默认策略本身不能证明流量被阻断。'],
    ['policy_unknown', 'forward', '需复核', '核心宿主策略未知',
      '检查实际使用的防火墙后端。Helper 只读取 nftables 的 ip filter FORWARD 默认策略。'],
    ['forwarding_unknown', 'forward', '需复核', '接口转发状态未知',
      '检查受管接口的转发状态能否读取，未知不能视作关闭。'],
    ['offline', 'coverage', '需复核', '总览显示 Agent 离线',
      '刷新节点总览，核对 Agent 服务和身份重连状态。离线时不能确认内核撤权。'],
    ['no_status', 'coverage', '缺少证据', '总览缺少在线状态',
      '刷新节点总览，确认分配记录仍指向当前节点。不能由此推断节点离线或已退役。'],
    ['unavailable', 'coverage', '缺少证据', '未取得完整观测',
      '核对节点在线状态、时钟、计划就绪情况、network.read 和 Helper 的 allow_inspection 设置。'],
    ['unsampled', 'coverage', '缺少证据', '尚未核对',
      '可在成员行核对单节点，或手动发起全网核对。批次完成版本复核后才更新诊断。']
  ];
  let model = null;

  function reset() {
    model = null;
    panel.hidden = true;
    filter.value = 'all';
    search.value = '';
    coverage.textContent = '';
    list.replaceChildren();
  }

  function update(view, locate) {
    const groups = new Map();
    function add(code, member, evidence) {
      if (!groups.has(code)) groups.set(code, []);
      groups.get(code).push({member, evidence});
    }
    const {members, nodes, samples, net, hub, orphaned} = view;
    if (!hub) add('hub', null, '当前核心数 ' + members.filter(m => m.role === 'hub').length);
    else if (!hub.endpoint) add('endpoint', hub, '已保存的核心配置');
    if (!members.some(m => m.role === 'spoke')) add('spoke', null, '未找到角色为 spoke 的成员');
    if (orphaned) add('acl', null, orphaned + ' 条规则未显示');

    let valid = 0;
    for (const member of members) {
      const uuid = member.node_uuid;
      if (!member.public_key) add('unregistered', member, '当前成员分配');
      const online = nodes.get(uuid)?.online;
      if (online === false) add('offline', member, '节点总览快照');
      else if (online !== true) add('no_status', member, '节点总览快照');
      const sample = samples.get(uuid);
      if (!sample) {
        add('unsampled', member, '当前没有采样');
        continue;
      }
      const {summary, data} = sample;
      if (summary.state === 'unknown') {
        add('unavailable', member, inspectionNotes(summary).join(' · '));
        continue;
      }
      valid++;
      const time = fmtTime(summary.observed_at);
      for (const [code, count] of Object.entries(summary.counts)) {
        if (code !== 'match' && count) add(code, member, count + ' 个 Peer · ' + time);
      }
      for (const code of summary.flags) {
        let detail = '';
        if (code === 'revision') detail = 'Hub ' + net.revision + ' / Helper ' + summary.committed_revision;
        if (code === 'forwarding') detail = data.expected_forwarding ? '期望开启，实际关闭' : '期望关闭，实际开启';
        add(code, member, detail ? detail + ' · ' + time : time);
      }
    }
    model = {view, groups, valid, locate};
    panel.hidden = false;
    render();
  }

  function render() {
    if (!model) return;
    const {view, groups, valid, locate} = model;
    const {net, members, samples, nodes} = view;
    const query = search.value.trim().toLowerCase();
    const unknown = samples.size - valid;
    list.replaceChildren();
    list.scrollTop = 0;
    let shown = 0;
    for (const [code, category, priority, title, advice] of catalog) {
      if (filter.value !== 'all' && filter.value !== category) continue;
      const rows = (groups.get(code) || []).filter(({member}) => {
        if (!query) return true;
        if (!member) return false;
        return [member.node_uuid, member.address, nodes.get(member.node_uuid)?.name]
          .some(value => value?.toLowerCase().includes(query));
      });
      if (!rows.length) continue;
      const section = el('details');
      const heading = el('summary');
      const tone = priority === '优先核对' ? 'off' : category === 'coverage' ? 'info' : 'warn';
      heading.appendChild(el('span', priority, 'pill ' + tone));
      const scope = rows[0].member ? rows.length + ' 个成员' : '网络级';
      heading.appendChild(el('strong', ' ' + title + ' · ' + scope));
      section.appendChild(heading);
      section.appendChild(el('p', advice, 'muted'));
      for (const {member, evidence} of rows) {
        const line = el('div', null, 'evidence');
        if (member) {
          const name = nodes.get(member.node_uuid)?.name || member.node_uuid;
          const jump = el('button', name + ' · ' + member.address);
          jump.type = 'button';
          jump.title = '在拓扑中定位成员 · ' + member.node_uuid;
          jump.addEventListener('click', () => locate(member));
          line.appendChild(jump);
        }
        line.appendChild(el('span', evidence));
        const sample = member && samples.get(member.node_uuid);
        if (sample?.data) {
          const detail = el('button', '查看采样');
          detail.type = 'button';
          detail.addEventListener('click', () => {
            if (model?.view !== view || view.samples.get(member.node_uuid) !== sample) return;
            showInspection(net, sample.data);
            byId('inspectionBox').scrollIntoView({block:'nearest'});
          });
          line.appendChild(detail);
        }
        section.appendChild(line);
      }
      section.open = shown === 0 && code !== 'unsampled';
      list.appendChild(section);
      shown++;
    }
    coverage.textContent = net.name + ' · rev ' + net.revision + ' · 全网 ' + members.length +
      ' 个成员 · 有效采样 ' + valid + ' · 未知 ' + unknown + ' · 未核对 ' +
      (members.length - samples.size) + ' · 当前显示 ' + shown + ' 类提示';
    if (!shown) {
      const filtered = query || filter.value !== 'all';
      list.appendChild(el('p', filtered ? '当前筛选没有匹配项。清空成员搜索可查看网络级提示。' :
        '当前采样和已保存配置未发现上述差异。仍需独立核验实际 ACL、路由和端到端连通性。', 'muted'));
    }
  }

  filter.addEventListener('change', render);
  search.addEventListener('input', render);
  return {reset, update};
})();

// Only draw the selected network's saved assignments. Samples belong to
// individual nodes, never to a link or an ACL decision.
const topology = (() => {
  const box = byId('topologyBox');
  const mode = byId('topologyMode');
  const focus = byId('topologyFocus');
  const graph = byId('topologyGraph');
  const info = byId('topologyInfo');
  const pageSize = 6;
  let view = null;

  function reset() {
    diagnostics.reset();
    view = null;
    historyPanel?.setSamples([]);
    box.hidden = true;
    for (const container of [focus, graph, info]) container.replaceChildren();
    byId('topologyTitle').textContent = '网络拓扑';
    byId('topologyWarning').textContent = '';
  }

  function open(net, members, rules) {
    reset();
    if (!isOwnerAccount || selectedNetID !== net.id || !members.length) return;
    const nodes = new Map(summaryNodes.map(n => [n.uuid, n]));
    const byUUID = new Map(members.map(m => [m.node_uuid, m]));
    if (byUUID.size !== members.length || members.some(m => !m.node_uuid ||
        (m.network_id != null && m.network_id !== net.id))) {
      setOrchMsg('成员与网络不匹配，无法绘制拓扑，请刷新网络。', true);
      return;
    }
    const hubs = members.filter(m => m.role === 'hub');
    const hub = hubs.length === 1 ? hubs[0] : null;
    const links = new Map(members.map(m => [m.node_uuid, new Map()]));
    function connect(from, to, field, rule) {
      const peers = links.get(from);
      if (!peers.has(to)) peers.set(to, {inbound:[], outbound:[]});
      peers.get(to)[field].push(rule);
    }
    let orphaned = 0;
    for (const rule of rules) {
      const {src_node_uuid:src, dst_node_uuid:dst} = rule;
      if (!links.has(src) || !links.has(dst) || src === dst ||
          (rule.network_id != null && rule.network_id !== net.id) ||
          !['tcp','udp','icmp'].includes(rule.protocol)) {
        orphaned++;
        continue;
      }
      connect(src, dst, 'outbound', rule);
      connect(dst, src, 'inbound', rule);
    }
    const warnings = [];
    if (!hub) warnings.push(hubs.length ? '存在多个核心，无法确定星型关系。' : '尚未指定核心，暂不画 Peer 连线。');
    else if (!hub.endpoint) warnings.push('核心尚未配置端点。');
    const missing = members.filter(m => !m.public_key).length;
    if (missing) warnings.push(missing + ' 个成员尚未登记公钥。');
    if (orphaned) warnings.push(orphaned + ' 条 ACL 信息无效，已从图中排除。');
    const warning = byId('topologyWarning');
    warning.hidden = warnings.length === 0;
    warning.textContent = warnings.join(' ');
    view = {net, nodes, byUUID, members, hub, links, orphaned, samples:new Map(),
      selected:hub || members[0], page:0};
    mode.value = 'peer';
    for (const m of members) {
      const option = el('option', label(m) + ' · ' + m.address);
      option.value = m.node_uuid;
      focus.appendChild(option);
    }
    byId('topologyTitle').textContent = net.name + ' · rev ' + net.revision +
      ' · ' + members.length + ' 个成员 · ' + rules.length + ' 条 ACL';
    box.hidden = false;
    render();
    diagnostics.update(view, locate);
  }

  function locate(member) {
    if (!view || view.byUUID.get(member.node_uuid) !== member) return;
    select(member, true);
    box.scrollIntoView({block:'nearest'});
  }

  function label(m) {
    return view.nodes.get(m.node_uuid)?.name || m.node_uuid;
  }

  function select(m, returnFocus = false) {
    if (!view || view.byUUID.get(m.node_uuid) !== m) return;
    view.selected = m;
    const index = mode.value === 'acl' ? 0 : view.members.filter(node => node !== view.hub).indexOf(m);
    view.page = Math.floor(Math.max(0, index) / pageSize);
    render();
    if (returnFocus) graph.querySelector('[aria-pressed="true"]')?.focus({preventScroll:true});
  }

  function card(m) {
    const node = view.nodes.get(m.node_uuid);
    const button = el('button', null, 'topology-node');
    button.type = 'button';
    button.ariaPressed = String(m === view.selected);
    button.title = label(m) + ' · ' + m.node_uuid + ' · ' + m.address;
    const summary = view.samples.get(m.node_uuid)?.summary;
    const role = m.role === 'hub' ? '核心' : '边缘';
    const status = node?.online === true ? '在线' : node?.online === false ? '离线' : '未知';
    button.appendChild(el('strong', label(m)));
    button.appendChild(el('small', m.address, 'mono'));
    button.appendChild(el('small', role + ' · Agent ' + status));
    button.appendChild(el('span', inspectionStates[summary?.state] || '未核对',
      'pill ' + (inspectionTones[summary?.state] || '')));
    button.addEventListener('click', () => select(m, true));
    return button;
  }

  function render() {
    if (!view) return;
    const {hub, selected, members, links} = view;
    const acl = mode.value === 'acl';
    const root = acl ? selected : hub;
    const relations = links.get(selected.node_uuid);
    focus.value = selected.node_uuid;
    const mates = members.filter(m => m !== root && (!acl || relations.has(m.node_uuid)));
    view.mates = mates;
    const start = pageSize * view.page;
    const page = mates.slice(start, start + pageSize);
    graph.replaceChildren();
    if (!root || !mates.length) {
      graph.className = 'flat';
      if (root) graph.appendChild(card(root));
      for (const m of page) graph.appendChild(card(m));
      if (root) graph.appendChild(el('span', acl ? '没有关联的放行规则' : '没有边缘成员', 'muted'));
    } else {
      graph.className = acl ? 'acl' : '';
      const left = el('div', null, 'topology-root');
      left.appendChild(card(root));
      graph.appendChild(left);
      const list = el('div');
      for (const m of page) {
        const branch = el('div', null, 'topology-branch');
        const wire = el('div', null, 'topology-wire');
        if (acl) {
          const {inbound, outbound} = relations.get(m.node_uuid);
          const arrows = [];
          if (outbound.length) arrows.push('→ ' + outbound.length);
          if (inbound.length) arrows.push('← ' + inbound.length);
          wire.appendChild(el('span', arrows.join(' ')));
        } else if (!root.public_key || !m.public_key) {
          wire.appendChild(el('span', '缺钥'));
        }
        branch.appendChild(wire);
        branch.appendChild(card(m));
        list.appendChild(branch);
      }
      graph.appendChild(list);
    }
    byId('topologyPages').hidden = mates.length <= pageSize;
    byId('topologyRange').textContent = (start + 1) + '–' + (start + page.length) + ' / ' + mates.length;
    byId('topologyPrev').disabled = start === 0;
    byId('topologyNext').disabled = start + pageSize >= mates.length;
    byId('topologyLegend').textContent = acl ?
      '紫线表示已配置的放行规则。→ 从左侧发出，← 向左侧发起，数字为规则数。边缘之间仍经核心转发。' :
      '蓝线按已保存角色绘制期望 Peer。节点标记来自各自的采样，不代表链路可达。';
    renderInfo(selected, relations);
  }

  function renderInfo(m, relations) {
    info.replaceChildren();
    info.appendChild(el('strong', label(m)));
    info.appendChild(el('p', m.node_uuid, 'mono muted'));
    info.appendChild(el('p', m.address + ' · ' + (m.public_key ? '已登记公钥' : '未登记公钥')));
    const sample = view.samples.get(m.node_uuid);
    if (sample) {
      const {summary, data} = sample;
      const notes = inspectionNotes(summary);
      const time = summary.observed_at ? fmtTime(summary.observed_at) : '';
      info.appendChild(el('p', [inspectionStates[summary.state], time, ...notes].filter(Boolean).join(' · ')));
      if (data) {
        const detail = el('button', '查看本次 Peer 采样');
        detail.type = 'button';
        detail.addEventListener('click', () => {
          if (view?.samples.get(m.node_uuid) !== sample) return;
          showInspection(view.net, data);
          byId('inspectionBox').scrollIntoView({block:'nearest'});
        });
        info.appendChild(detail);
      }
    } else {
      info.appendChild(el('p', '可使用「核对全网 Peer」或成员行的「核对 Peer」更新标记。', 'muted'));
    }
    info.appendChild(el('strong', '关联 ACL · ' + relations.size + ' 个对端'));
    for (const [uuid, pair] of relations) {
      const other = view.byUUID.get(uuid);
      for (const direction of ['outbound','inbound']) {
        if (!pair[direction].length) continue;
        const rules = pair[direction].map(r => r.protocol.toUpperCase() + (r.ports ? ' ' + r.ports : ''));
        const prefix = direction === 'outbound' ? '发往 ' : '来自 ';
        const button = el('button', prefix + label(other) + ' · ' + rules.join(' / '));
        button.type = 'button';
        button.addEventListener('click', () => select(other, true));
        info.appendChild(button);
      }
    }
  }

  function samples(net, entries) {
    if (!view || view.net !== net || !isOwnerAccount || net.id !== selectedNetID) return;
    view.samples = new Map(entries.map(item => [item.uuid, item]));
    historyPanel?.setSamples(entries.map(item => item.data?.sample_ref).filter(Boolean));
    render();
    diagnostics.update(view, locate);
  }

  function clearSamples() {
    if (!view?.samples.size) return;
    view.samples.clear();
    historyPanel?.setSamples([]);
    render();
    diagnostics.update(view, locate);
  }

  mode.addEventListener('change', () => {
    if (!view) return;
    select(view.selected);
  });
  focus.addEventListener('change', () => {
    const m = view?.byUUID.get(focus.value);
    if (m) select(m);
  });
  byId('topologyPrev').addEventListener('click', () => {
    if (view && view.page > 0) { view.page--; render(); }
  });
  byId('topologyNext').addEventListener('click', () => {
    if (view && (view.page + 1) * pageSize < view.mates.length) { view.page++; render(); }
  });
  return {open, reset, samples, clearSamples};
})();

function resetNetworkView() {
  schedulePanel?.reset();
  patrolPanel?.reset();
  historyPanel?.reset();
  topology.reset();
  clearInspection();
  byId('batchStart').disabled = true;
  byId('batchStart').onclick = null;
  networkEpoch++;
  clearPreview();
  closeReview();
  for (const id of ['memberRows', 'aclRows', 'aclSrcSelect', 'aclDstSelect', 'runRows']) byId(id).replaceChildren();
  byId('runsBox').hidden = true;
  byId('addAclBtn').disabled = true;
  return networkEpoch;
}

function reviewMember(net, member, remove, epoch) {
  if (submitting || !isOwnerAccount || epoch !== networkEpoch || net.id !== selectedNetID) return;
  closeReview();
  const uuid = member.node_uuid;
  review = { net, uuid, remove, epoch };
  byId('memberTitle').textContent = remove ? '移除网络成员' : '轮换 WireGuard 密钥';
  byId('memberTarget').textContent = net.name + ' · ' + net.interface_name + ' · rev ' + net.revision + ' · ' + member.address + ' · ' + uuid;
  byId('memberImpact').textContent = remove ?
    (member.role === 'hub' ? '这是核心节点。移除后需要重新指定核心才能组网。' : '') +
    '将删除关联 ACL 并隔离旧地址。需重新下发计划、检查存活节点的 Peer，并单独处理离线和退役节点。' :
    '换钥可能中断连接。请重新下发计划并核对旧公钥已移除。';
  byId('memberChallenge').textContent = remove ? '输入上方完整节点 UUID' : '输入 ROTATE 确认';
  byId('memberSubmit').textContent = remove ? '确认移除' : '确认换钥';
  byId('memberError').textContent = '';
  byId('memberDialog').showModal();
}

byId('memberCancel').addEventListener('click', closeReview);
byId('memberDialog').addEventListener('cancel', closeReview);
byId('memberSubmit').addEventListener('click', async () => {
  if (!review || submitting || !isOwnerAccount) return;
  const {net, uuid, remove, epoch} = review;
  if (epoch !== networkEpoch || net.id !== selectedNetID) return closeReview();
  if (byId('memberConfirm').value.trim() !== (remove ? uuid : 'ROTATE')) {
    byId('memberError').textContent = '确认内容不匹配，请重新核对。';
    return;
  }
  const otp = byId('memberOTP').value.trim();
  closeReview();
  clearPreview();
  submitting = true;
  const node = encodeURIComponent(uuid);
  const target = net.name + ' · ' + uuid;
  setOrchMsg(target + ' 正在提交，请勿重复操作。', false);
  try {
    const result = remove ?
      await apiSend('/api/admin/fabric/networks/' + net.id + '/members/' + node, 'DELETE',
        {confirm_uuid: uuid, base_revision: net.revision}, otp) :
      await apiSend('/api/admin/fabric/nodes/' + node + '/rotate-key', 'POST',
        {interface: net.interface_name, network_id: net.id, confirm: 'ROTATE'}, otp);
    if (remove ? result?.removed_uuid !== uuid || result.requires_plan_apply !== true || result.address_quarantined !== true :
        result?.interface !== net.interface_name || !result.public_key) throw new Error('响应未确认目标');
    setOrchMsg(target + (remove ? ' 已移除成员并隔离地址。' : ` 已轮换密钥（新 KeyID=${result.key_id || '未知'}）。`) +
      '请重新预览、下发并核对存活节点的 Peer。', false);
  } catch (err) {
    if (err.status === 401) {
      setOrchMsg(target + ' 验证未通过，请检查登录状态和二次验证码。', true);
    } else if (remove && err.status === 409) {
      setOrchMsg(target + ' 网络版本已变化，请重新核对成员和版本后再确认。', true);
    } else {
      setOrchMsg(target + ' 操作未确认。' + err.message +
        (remove ? ' 请刷新后核对成员和版本。' : ' 请核对本机与 Hub 公钥，必要时用生成公钥操作同步，勿重复换钥。'), true);
    }
  } finally {
    submitting = false;
    observations.delete(uuid);
    renderTable();
    renderDetail();
    if (selectedNetID === net.id) await loadNetworks();
  }
});

async function loadNetworks() {
  overviewPanel?.invalidate();
  if (!isOwnerAccount) return;
  const epoch = resetNetworkView();
  try {
    const networks = await apiGet('/api/admin/fabric/networks') || [];
    if (epoch !== networkEpoch) return;
    fabricNetworks = networks;
    overviewPanel?.ready();
    byId('kNets').textContent = fabricNetworks.length ? `${fabricNetworks.length} 个网络` : '0（未创建）';
    const sel = byId('netSelect');
    sel.replaceChildren();
    if (!fabricNetworks.length) {
      sel.appendChild(el('option', '暂无网络，请先创建', ''));
      selectedNetID = 0;
      byId('memberRows').replaceChildren();
      byId('planBox').hidden = true;
      byId('runsBox').hidden = true;
      return;
    }
    for (const net of fabricNetworks) {
      const opt = el('option', `${net.name} · ${net.cidr} · ${net.interface_name} · rev ${net.revision}`, '');
      opt.value = String(net.id);
      sel.appendChild(opt);
    }
    const target = networkTarget(fabricNetworks, selectedNetID, location.search);
    if (!target) {
      selectedNetID = 0;
      sel.selectedIndex = -1;
      setOrchMsg('指定网络不可用，请明确选择网络。', true);
      return;
    }
    selectedNetID = target;
    sel.value = String(selectedNetID);
    await loadSelectedNetworkDetails();
  } catch (e) {
    if (epoch !== networkEpoch) return;
    setOrchMsg('加载星型网络失败：' + e.message, true);
  }
}

async function loadSelectedNetworkDetails() {
  if (!selectedNetID) return;
  const epoch = resetNetworkView();
  const net = fabricNetworks.find(n => n.id === selectedNetID);
  if (!net) return;
  try {
    const [allocs, acls, runs] = await Promise.all([
      apiGet(`/api/admin/fabric/networks/${selectedNetID}/allocations`),
      apiGet(`/api/admin/fabric/networks/${selectedNetID}/acls`),
      apiGet(`/api/admin/fabric/networks/${selectedNetID}/runs`),
    ]);
    if (epoch !== networkEpoch) return;
    byId('addAclBtn').disabled = false;
    const aclSrcSel = byId('aclSrcSelect');
    const aclDstSel = byId('aclDstSelect');
    if (aclSrcSel && aclDstSel) {
      aclSrcSel.replaceChildren();
      aclDstSel.replaceChildren();
      for (const m of (allocs || [])) {
        const o1 = el('option', `${nodeLabel(m.node_uuid)} (${m.address})`, '');
        o1.value = m.node_uuid;
        aclSrcSel.appendChild(o1);
        const o2 = el('option', `${nodeLabel(m.node_uuid)} (${m.address})`, '');
        o2.value = m.node_uuid;
        aclDstSel.appendChild(o2);
      }
    }
    const aclRows = byId('aclRows');
    if (aclRows) {
      aclRows.replaceChildren();
      if (!acls || !acls.length) {
        const tr = document.createElement('tr');
        const td = el('td', '暂无放行规则（默认拒绝受管接口全部入站/转发流量）。', 'muted');
        td.colSpan = 6;
        tr.appendChild(td);
        aclRows.appendChild(tr);
      } else {
        for (const r of acls) {
          const tr = document.createElement('tr');
          tr.appendChild(el('td', nodeLabel(r.src_node_uuid)));
          tr.appendChild(el('td', nodeLabel(r.dst_node_uuid)));
          tr.appendChild(el('td', r.protocol, 'mono'));
          tr.appendChild(el('td', r.ports || '-', 'mono'));
          tr.appendChild(el('td', r.description || '-', 'muted'));
          const tdDel = document.createElement('td');
          const delBtn = el('button', '删除', '');
          delBtn.type = 'button';
          delBtn.addEventListener('click', async () => {
            try {
              await apiSend(`/api/admin/fabric/networks/${selectedNetID}/acls/${r.id}`, 'DELETE', {});
              setOrchMsg('已删除 ACL 规则，请重新生成计划预览并应用。', false);
              await loadNetworks();
            } catch (err) {
              setOrchMsg('删除 ACL 失败：' + err.message, true);
            }
          });
          tdDel.appendChild(delBtn);
          tr.appendChild(tdDel);
          aclRows.appendChild(tr);
        }
      }
    }
    const tbody = byId('memberRows');
    tbody.replaceChildren();
    if (!allocs || !allocs.length) {
      const tr = document.createElement('tr');
      const td = el('td', '该网络暂无成员节点，请先在上方分配 IP。', 'muted');
      td.colSpan = 6;
      tr.appendChild(td);
      tbody.appendChild(tr);
    } else {
      for (const m of allocs) {
        const tr = document.createElement('tr');
        tr.appendChild(el('td', nodeLabel(m.node_uuid)));
        tr.appendChild(el('td', m.address, 'mono'));

        const tdRole = document.createElement('td');
        const roleSel = document.createElement('select');
        ['spoke', 'hub'].forEach(r => {
          const o = el('option', r, '');
          o.value = r;
          roleSel.appendChild(o);
        });
        roleSel.value = m.role || 'spoke';
        tdRole.appendChild(roleSel);
        tr.appendChild(tdRole);

        const tdEp = document.createElement('td');
        const epInput = document.createElement('input');
        epInput.value = m.endpoint || '';
        epInput.placeholder = 'hub 必填 host:51820';
        epInput.style.width = '160px';
        const portInput = document.createElement('input');
        portInput.value = String(m.listen_port || 51820);
        portInput.style.width = '74px';
        portInput.style.marginLeft = '6px';
        tdEp.appendChild(epInput);
        tdEp.appendChild(portInput);
        tr.appendChild(tdEp);

        tr.appendChild(el('td', m.public_key ? m.public_key.slice(0, 20) + '…' : '未生成（需 keygen）', m.public_key ? 'mono' : 'muted'));

        const tdAct = document.createElement('td');
        const saveBtn = el('button', '保存角色/端点', '');
        saveBtn.type = 'button';
        saveBtn.addEventListener('click', async () => {
          try {
            await apiSend(`/api/admin/fabric/networks/${selectedNetID}/members/${encodeURIComponent(m.node_uuid)}`, 'PUT', {
              role: roleSel.value,
              endpoint: epInput.value.trim(),
              listen_port: Number(portInput.value || 51820),
            });
            setOrchMsg(`已更新成员 ${nodeLabel(m.node_uuid)} 配置。`, false);
            await loadNetworks();
          } catch (err) {
            setOrchMsg('更新成员失败：' + err.message, true);
          }
        });
        const kgBtn = el('button', '本机生成公钥', '');
        kgBtn.type = 'button';
        kgBtn.style.marginLeft = '6px';
        kgBtn.addEventListener('click', async () => {
          try {
            setOrchMsg(`正在请求 ${nodeLabel(m.node_uuid)} 的 pierops-net-helper 本地生成 X25519 密钥...`, false);
            const info = await apiSend(`/api/admin/fabric/nodes/${encodeURIComponent(m.node_uuid)}/keygen`, 'POST', {
              interface: net ? net.interface_name : 'pf0',
              network_id: selectedNetID,
            });
            setOrchMsg(`节点公钥就绪（KeyID=${info.key_id}，私钥仅留存节点本机 0600）。`, false);
            await loadNetworks();
          } catch (err) {
            setOrchMsg('生成公钥失败：' + err.message, true);
          }
        });
        const rotBtn = el('button', '轮换密钥', '');
        rotBtn.type = 'button';
        rotBtn.style.marginLeft = '6px';
        rotBtn.addEventListener('click', () => reviewMember(net, m, false, epoch));
        const removeBtn = el('button', '移除成员', 'danger');
        removeBtn.type = 'button';
        removeBtn.addEventListener('click', () => reviewMember(net, m, true, epoch));
        tdAct.appendChild(saveBtn);
        tdAct.appendChild(kgBtn);
        tdAct.appendChild(rotBtn);
        tdAct.appendChild(removeBtn);
        const inspectBtn = el('button', '核对 Peer');
        inspectBtn.type = 'button';
        inspectBtn.addEventListener('click', () => inspectMember(net, m, epoch));
        tdAct.appendChild(inspectBtn);
        tr.appendChild(tdAct);
        tbody.appendChild(tr);
      }
    }

    historyPanel?.open(net);
    schedulePanel?.open(net, allocs?.length || 0);
    if (allocs?.length) {
      topology.open(net, allocs, acls || []);
      patrolPanel?.open(net, allocs, epoch);
      byId('batchStart').disabled = false;
      byId('batchStart').onclick = () => inspectNetwork(net, allocs, epoch);
    }

    const runsBox = byId('runsBox');
    const runRows = byId('runRows');
    runRows.replaceChildren();
    if (Array.isArray(runs) && runs.length) {
      runsBox.hidden = false;
      for (const r of runs) {
        const tr = document.createElement('tr');
        tr.appendChild(el('td', r.plan_id, 'mono'));
        tr.appendChild(el('td', `rev ${r.base_revision} → ${r.target_revision}`, 'mono'));
        const cls = r.status === 'committed' ? 'pill ok' : (r.status === 'rolled_back' || r.status === 'partial_committed' ? 'pill warn' : 'pill off');
        const tdSt = document.createElement('td');
        tdSt.appendChild(el('span', r.status, cls));
        tr.appendChild(tdSt);
        tr.appendChild(el('td', r.summary || '-', 'muted'));
        tr.appendChild(el('td', fmtTime(r.updated_at), 'muted'));
        runRows.appendChild(tr);
      }
    } else {
      runsBox.hidden = true;
    }
  } catch (e) {
    if (epoch !== networkEpoch) return;
    setOrchMsg('加载网络成员失败：' + e.message, true);
  }
}

async function previewCurrentPlan() {
  if (!isOwnerAccount || !selectedNetID || submitting) return;
  clearPreview();
  const epoch = previewEpoch;
  setOrchMsg('', false);
  try {
    const plan = await apiGet(`/api/admin/fabric/networks/${selectedNetID}/plan`);
    if (epoch !== previewEpoch) return;
    if (plan?.network_id !== selectedNetID) throw new Error('预览网络不匹配');
    lastPreviewPlan = plan;
    byId('planWarnings').textContent = (plan.warnings || []).join(' ');
    byId('planWarnings').hidden = !plan.warnings?.length;
    byId('planBox').hidden = false;
    byId('planTitle').textContent = `星型计划预览 · ${plan.network_name} (${plan.plan_id})`;
    const badge = byId('planReadyBadge');
    badge.textContent = plan.ready ? '可执行（Ready）' : '存在阻塞项（Not Ready）';
    badge.className = plan.ready ? 'pill ok' : 'pill warn';
    byId('planMeta').textContent = `base_revision=${plan.base_revision} → target_revision=${plan.target_revision} · plan_digest=${plan.plan_digest}`;
    byId('planErrors').textContent = Array.isArray(plan.errors) && plan.errors.length ? ('阻塞项：' + plan.errors.join('；')) : '';
    byId('planJson').textContent = JSON.stringify(plan, null, 2);
    byId('applyPlanBtn').disabled = !plan.ready;
    byId('confirmDigestInput').value = '';
  } catch (e) {
    if (epoch !== previewEpoch) return;
    setOrchMsg('生成计划预览失败：' + e.message, true);
  }
}

let summaryEpoch = 0;
async function loadInitial() {
  patrolPanel?.halt();
  const epoch = ++summaryEpoch;
  setStatus('', false);
  try {
    const data = await apiGet('/api/admin/dashboard/summary');
    if (epoch !== summaryEpoch) return;
    const role = data.role || 'unknown';
    byId('roleBadge').textContent = '角色：' + role;
    isOwnerAccount = role === 'owner';
    byId('navAccess').hidden = !isOwnerAccount;
    byId('navAudit').hidden = !isOwnerAccount;
    byId('orchCard').hidden = !isOwnerAccount;
    if (!isOwnerAccount) {
      overviewPanel?.invalidate();
      resetNetworkView();
      selectedNetID = 0;
      fabricNetworks = [];
      byId('netSelect').replaceChildren();
      byId('kNets').textContent = '仅 owner 可编排';
    }

    observations.clear();
    summaryNodes = (data.nodes || []).filter(n => isOwnerAccount || n.modules?.includes('fabric'));
    const allocSel = byId('allocNodeSelect');
    if (allocSel) {
      allocSel.replaceChildren();
      for (const n of summaryNodes) {
        const opt = el('option', `${n.name || n.uuid} (${n.uuid.slice(0, 8)})`, '');
        opt.value = n.uuid;
        allocSel.appendChild(opt);
      }
    }

    const params = new URLSearchParams(location.search);
    const preferred = params.get('node') || '';
    if (preferred && !summaryNodes.some(n => n.uuid === preferred)) {
      selectedUUID = '';
      renderTable();
      renderDetail();
      setStatus('指定节点不在当前 Fabric 范围内。', true);
      return;
    }
    if (preferred) {
      selectedUUID = preferred;
    } else if (!summaryNodes.some(n => n.uuid === selectedUUID)) {
      selectedUUID = summaryNodes[0]?.uuid || '';
    }
    renderTable();
    renderDetail();
    await Promise.all([probeAllReadyNodes(), loadNetworks()]);
  } catch (e) {
    if (epoch !== summaryEpoch) return;
    setStatus('加载节点列表失败：' + e.message, true);
  }
}

byId('refreshAllBtn').addEventListener('click', () => loadInitial());
byId('refreshOneBtn').addEventListener('click', () => {
  if (selectedUUID) probeNode(selectedUUID);
});
byId('reloadNetsBtn').addEventListener('click', () => loadNetworks());
byId('netSelect').addEventListener('change', ev => {
  selectedNetID = Number(ev.target.value || 0);
  byId('planBox').hidden = true;
  loadSelectedNetworkDetails();
});
byId('createNetBtn').addEventListener('click', async () => {
  try {
    const created = await apiSend('/api/admin/fabric/networks', 'POST', {
      name: byId('newNetName').value.trim(),
      cidr: byId('newNetCidr').value.trim(),
      interface_name: byId('newNetIface').value.trim(),
      route_table: Number(byId('newNetTable').value || 51820),
    });
    selectedNetID = created.id;
    setOrchMsg(`已创建星型网络 ${created.name} (${created.cidr})。`, false);
    await loadNetworks();
  } catch (e) {
    setOrchMsg('创建网络失败：' + e.message, true);
  }
});
byId('allocBtn').addEventListener('click', async () => {
  if (!selectedNetID) return;
  const uuid = byId('allocNodeSelect').value;
  if (!uuid) return;
  try {
    const alloc = await apiSend(`/api/admin/fabric/networks/${selectedNetID}/allocate`, 'POST', {
      node_uuid: uuid,
      preferred_ip: byId('allocPrefIp').value.trim(),
    });
    setOrchMsg(`已为 ${nodeLabel(uuid)} 分配 IP：${alloc.address}。`, false);
    observations.delete(uuid);
    renderTable();
    renderDetail();
    byId('allocPrefIp').value = '';
    await loadNetworks();
  } catch (e) {
    setOrchMsg('分配 IP 失败：' + e.message, true);
  }
});
byId('previewPlanBtn').addEventListener('click', () => previewCurrentPlan());
byId('addAclBtn').addEventListener('click', async () => {
  if (!selectedNetID) return;
  const proto = byId('aclProtoSelect').value;
  const rawPorts = byId('aclPortsInput').value.trim();
  const ports = rawPorts ? rawPorts.split(',').map(s => Number(s.trim())).filter(n => Number.isInteger(n) && n >= 1 && n <= 65535) : [];
  try {
    await apiSend(`/api/admin/fabric/networks/${selectedNetID}/acls`, 'POST', {
      src_node_uuid: byId('aclSrcSelect').value,
      dst_node_uuid: byId('aclDstSelect').value,
      protocol: proto,
      ports,
      description: byId('aclDescInput').value.trim(),
    });
    byId('aclPortsInput').value = '';
    byId('aclDescInput').value = '';
    setOrchMsg('已添加 ACL 放行规则并递增网络版本，请重新生成计划预览。', false);
    await loadNetworks();
  } catch (e) {
    setOrchMsg('添加 ACL 规则失败：' + e.message, true);
  }
});
byId('applyPlanBtn').addEventListener('click', async () => {
  if (!isOwnerAccount || !selectedNetID || !lastPreviewPlan || !lastPreviewPlan.ready || lastPreviewPlan.network_id !== selectedNetID || submitting) return;
  const confirmDigest = byId('confirmDigestInput').value.trim();
  if (confirmDigest !== lastPreviewPlan.plan_digest) {
    setOrchMsg('请粘贴完整的 plan_digest 以二次确认执行。', true);
    return;
  }
  try {
    const plan = lastPreviewPlan;
    clearPreview();
    setOrchMsg('正在执行分阶段星型组网（Stage → Apply → Commit）...', false);
    const detail = await apiSend(`/api/admin/fabric/networks/${selectedNetID}/apply`, 'POST', {
      base_revision: plan.base_revision,
      confirm_digest: confirmDigest,
    });
    setOrchMsg(`编排完成：${detail.run.status}（${detail.run.summary || ''}）`, false);
    await loadNetworks();
  } catch (e) {
    setOrchMsg('编排未完全成功：' + e.message, true);
    await loadNetworks();
  }
});

loadInitial();
