'use strict';

const byId = id => document.getElementById(id);

let summaryNodes = [];
let observations = new Map(); // uuid -> { state: 'unknown'|'loading'|'ok'|'error', data?, error? }
let selectedUUID = '';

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

async function apiGet(path) {
  const res = await fetch(path, { credentials: 'same-origin' });
  const body = await res.json().catch(() => ({}));
  if (!res.ok || body.status === 'error') {
    throw new Error(body.message || body.error || ('HTTP ' + res.status));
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
    tdPlan.appendChild(el('span', '计划：未配置', 'pill'));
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
  badges.appendChild(el('span', '计划：未配置（P7 只读）', 'pill'));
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
    ifaceList.appendChild(el('p', '当前未发现活动 WireGuard 接口。', 'muted'));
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
  observations.set(uuid, { state: 'loading' });
  renderTable();
  if (selectedUUID === uuid) renderDetail();
  try {
    const data = await apiGet(`/api/admin/fabric/nodes/${encodeURIComponent(uuid)}/status`);
    observations.set(uuid, { state: 'ok', data });
  } catch (e) {
    observations.set(uuid, { state: 'error', error: e.message || String(e) });
  }
  renderTable();
  if (selectedUUID === uuid) renderDetail();
}

async function probeAllReadyNodes() {
  const targets = summaryNodes.filter(n => n.online && Array.isArray(n.capabilities) && n.capabilities.includes('network.read'));
  await Promise.all(targets.map(n => probeNode(n.uuid)));
}

async function loadInitial() {
  setStatus('', false);
  try {
    const data = await apiGet('/api/admin/dashboard/summary');
    const role = data.role || 'unknown';
    byId('roleBadge').textContent = '角色：' + role;
    const isOwner = role === 'owner';
    byId('navAccess').hidden = !isOwner;
    byId('navAudit').hidden = !isOwner;

    summaryNodes = Array.isArray(data.nodes) ? data.nodes : [];
    const params = new URLSearchParams(location.search);
    const preferred = params.get('node') || '';
    if (preferred && summaryNodes.some(n => n.uuid === preferred)) {
      selectedUUID = preferred;
    } else if (!selectedUUID && summaryNodes.length) {
      selectedUUID = summaryNodes[0].uuid;
    }
    renderTable();
    renderDetail();
    await probeAllReadyNodes();
  } catch (e) {
    setStatus('加载节点列表失败：' + e.message, true);
  }
}

byId('refreshAllBtn').addEventListener('click', () => loadInitial());
byId('refreshOneBtn').addEventListener('click', () => {
  if (selectedUUID) probeNode(selectedUUID);
});

loadInitial();
