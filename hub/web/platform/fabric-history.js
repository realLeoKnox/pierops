'use strict';

// Appended to the embedded Fabric script. History is loaded only on demand.
historyPanel = (() => {
  const box = byId('historyBox');
  const from = byId('historyFrom');
  const to = byId('historyTo');
  const rows = byId('historyRows');
  const status = byId('historyStatus');
  const save = byId('historySave');
  const capture = byId('historyCapture');
  const refresh = byId('historyLoad');
  const compare = byId('historyCompare');
  let net = null;
  let refs = [];
  let generation = 0;
  let busy = false;

  function clearDiff() {
    rows.replaceChildren();
    byId('historyTable').hidden = true;
    status.textContent = '';
  }

  function controls() {
    const locked = busy || !isOwnerAccount || !net || net.id !== selectedNetID;
    from.disabled = to.disabled = refresh.disabled = save.disabled = locked;
    capture.disabled = locked || !refs.length || refs.length > 256;
    capture.textContent = refs.length > 256 ? '采样超出 256 份上限' : '附带采样保存（' + refs.length + '）';
    compare.disabled = locked || !from.value || !to.value || Number(from.value) >= Number(to.value);
  }

  function reset() {
    alertPanel.reset();
    generation++;
    net = null;
    refs = [];
    busy = false;
    box.hidden = true;
    box.open = false;
    byId('historyTarget').textContent = '';
    from.replaceChildren();
    to.replaceChildren();
    clearDiff();
    controls();
  }

  function open(network) {
    reset();
    if (!isOwnerAccount || selectedNetID !== network.id) return;
    net = network;
    alertPanel.open(network);
    byId('historyTarget').textContent = net.name + ' · 当前配置 rev ' + net.revision;
    box.hidden = false;
    controls();
  }

  function setSamples(samples) {
    refs = samples;
    controls();
  }

  function presentList(list) {
    from.replaceChildren();
    to.replaceChildren();
    for (const item of list) {
      const text = '#' + item.id + ' · ' + fmtTime(item.created_at) + ' · rev ' +
        item.revision + ' · 采样 ' + item.samples + '/' + item.members;
      for (const select of [from, to]) {
        const option = el('option', text);
        option.value = String(item.id);
        select.appendChild(option);
      }
    }
    if (list.length >= 2) from.value = String(list[1].id);
  }

  async function request(action, scheduledRun) {
    if (busy || !net || !isOwnerAccount || selectedNetID !== net.id) return;
    if (action === 'capture' && capture.disabled || action === 'compare' && compare.disabled) return;
    if (scheduledRun && (scheduledRun !== batch || scheduledRun.net !== net ||
        refs.length !== scheduledRun.items.length - scheduledRun.totals.unknown ||
        !refs.every((ref,i) => ref === scheduledRun.references[i]))) return;
    const target = net;
    const current = ++generation;
    const path = '/api/admin/fabric/networks/' + target.id + '/snapshots';
    const stale = () => current !== generation || !isOwnerAccount || selectedNetID !== target.id;
    busy = true;
    controls();
    clearDiff();
    status.textContent = '处理中…';
    let saved = '';
    let snapshot;
    const deadline = scheduledRun ? new AbortController() : null;
    const timeout = deadline && setTimeout(() => deadline.abort(), 30000);
    try {
      if (action === 'compare') {
        const ids = [from.value, to.value];
        const results = await Promise.all(ids.map(id => apiGet(path + '/' + id)));
        if (stale()) return;
        if (results.some((r, i) => r?.network_id !== target.id || String(r.id) !== ids[i] ||
            !Array.isArray(r.nodes) || !Array.isArray(r.rules))) throw Error();
        showChanges(results[0], results[1]);
        return;
      }
      if (action === 'save' || action === 'capture') {
        const sampleRefs = action === 'capture' ? refs : [];
        const data = await apiSend(path, 'POST', {base_revision:target.revision, sample_refs:sampleRefs}, undefined, deadline?.signal);
        if (stale()) return;
        if (data?.network_id !== target.id || data.revision !== target.revision ||
            data.samples !== sampleRefs.length || !data.id) throw Error();
        snapshot = data;
        alertPanel.refresh();
        saved = '已保存 #' + data.id + '，采样 ' + data.samples + '/' + data.members + '。';
      }
      const list = await apiGet(path, deadline?.signal);
      if (stale()) return;
      if (!Array.isArray(list) || list.some(r => r.network_id !== target.id)) throw Error();
      presentList(list);
      status.textContent = saved + (list.length < 2 ? '至少保存两份快照后可对比。' : '请选择同一网络中较早与较晚的快照。');
      return snapshot;
    } catch (err) {
      if (stale()) return;
      clearDiff();
      if (err.status === 401 || err.status === 403) {
        reset();
        setOrchMsg('无权访问快照，请重新核对登录状态和权限。', true);
        return;
      }
      const errors = {
        409:'网络版本已变化，请刷新网络并重新核对。',
        422:'采样引用失效或不属于当前版本，请重新采样。未降级保存配置。',
        413:'快照超过大小上限，请减少采样范围。'
      };
      if (snapshot && scheduledRun) {
        status.textContent = saved + '历史列表未刷新。';
        return {...snapshot, refreshFailed:true};
      }
      status.textContent = saved + (errors[err.status] || '结果未确认，请刷新历史核实，避免重复保存。');
    } finally {
      if (deadline) clearTimeout(timeout);
      if (!stale()) {
        busy = false;
        controls();
      }
    }
  }

  function showChanges(before, after) {
    const index = (list, key) => new Map(list.map(item => [item[key], item]));
    const left = index(before.nodes, 'uuid');
    const right = index(after.nodes, 'uuid');
    const union = (a, b) => new Set([...a.keys(), ...b.keys()]);
    const yesNo = value => value === true ? '开启' : value === false ? '关闭' : '未知';
    const describe = m => m ? m.role + ' · ' + m.address : '未分配';
    const allowed = peer => peer ? peer.allowed_ips.join(', ') || '空集合' : '无此 Peer';
    let changes = 0;
    let comparable = 0;
    function row(name, field, a, b, evidence = false) {
      if (!evidence && a === b) return;
      if (!evidence) changes++;
      const tr = el('tr', null, evidence ? 'muted' : '');
      for (const value of [name, field, a, b]) tr.appendChild(el('td', value));
      rows.appendChild(tr);
    }
    row('网络', 'Hub 版本', before.revision, after.revision);
    for (const uuid of union(left, right)) {
      const a = left.get(uuid);
      const b = right.get(uuid);
      if (!a || !b) {
        row(uuid, '期望成员', describe(a), describe(b));
        continue;
      }
      row(uuid, '角色', a.role, b.role);
      row(uuid, '分配地址', a.address, b.address);
      row(uuid, '配置监听端口', a.listen_port || '默认', b.listen_port || '默认');
      row(uuid, '登记公钥指纹', a.fingerprint || '未登记', b.fingerprint || '未登记');
      const x = a.sample;
      const y = b.sample;
      if (!x || !y || !(Date.parse(x.observed_at) < Date.parse(y.observed_at))) {
        row(uuid, '无法判断实测变化', x ? fmtTime(x.observed_at) : '未采样',
          y ? fmtTime(y.observed_at) : '未采样', true);
        continue;
      }
      comparable++;
      row(uuid, '采样时间', fmtTime(x.observed_at), fmtTime(y.observed_at), true);
      row(uuid, 'Helper 提交版本', x.committed_revision, y.committed_revision);
      row(uuid, '接口公钥指纹', x.fingerprint, y.fingerprint);
      row(uuid, '接口转发', yesNo(x.forwarding), yesNo(y.forwarding),
        x.forwarding == null || y.forwarding == null);
      row(uuid, '宿主 FORWARD 默认策略', x.forward_policy, y.forward_policy,
        x.forward_policy === 'unknown' || y.forward_policy === 'unknown');
      for (const state of ['missing', 'extra', 'removed_key', 'allowed_ips_changed']) {
        row(uuid, peerStates[state] + ' 数量', x.peer_issues[state] || 0, y.peer_issues[state] || 0);
      }
      const oldPeers = index(x.peers, 'fingerprint');
      const newPeers = index(y.peers, 'fingerprint');
      for (const key of union(oldPeers, newPeers)) {
        const kind = !oldPeers.has(key) ? '新增 Peer' : !newPeers.has(key) ? '移除 Peer' : 'AllowedIPs';
        row(uuid, kind + ' · ' + key, allowed(oldPeers.get(key)), allowed(newPeers.get(key)));
      }
    }
    // Compare semantic rule tuples, including duplicates, independent of database row IDs.
    const rules = new Map();
    for (const [side, snapshot] of [before, after].entries()) {
      for (const rule of snapshot.rules) {
        const ports = rule.ports.split(',').sort().join(',');
        const key = JSON.stringify([rule.source, rule.destination, rule.protocol, ports]);
        if (!rules.has(key)) rules.set(key, {rule, counts:[0,0]});
        rules.get(key).counts[side]++;
      }
    }
    for (const {rule, counts} of rules.values()) {
      row(rule.source + ' → ' + rule.destination, 'ACL · ' + rule.protocol + ' ' + rule.ports,
        counts[0], counts[1]);
    }
    byId('historyTable').hidden = !rows.children.length;
    status.textContent = '快照 #' + before.id + ' → #' + after.id + ' · ' + changes +
      ' 项变化 · 可对比实测的成员 ' + comparable + ' 个。未知或重复采样不计作实测变化。';
  }

  for (const control of [from, to]) control.addEventListener('change', () => {
    clearDiff();
    controls();
    if (compare.disabled) status.textContent = '请选择两份不同的快照，较早的放在前面。';
  });
  box.addEventListener('toggle', () => { if (box.open && !from.value) request('list'); });
  refresh.addEventListener('click', () => request('list'));
  save.addEventListener('click', () => request('save'));
  capture.addEventListener('click', () => request('capture'));
  compare.addEventListener('click', () => request('compare'));
  return {reset, open, setSamples, captureRun:run => request('capture',run), ready:() => !!net && !busy};
})();
