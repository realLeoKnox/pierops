'use strict';

const alertPanel = (() => {
  const box = byId('alertBox');
  const status = byId('alertStatus');
  const rows = byId('alertRows');
  const scroll = byId('alertScroll');
  const filter = byId('alertFilter');
  const query = byId('alertQuery');
  const reload = byId('alertRefresh');
  const names = {...peerStates, revision:'Hub 与 Helper 版本不同', key:'本机公钥与登记不符',
    forwarding:'接口转发与角色不符', forward_drop:'核心宿主 FORWARD 默认 DROP'};
  const states = {pending:'待确认', ack:'已确认', cleared:'已恢复', left:'成员退出', role_changed:'角色变化'};
  const stateOf = a => a.closure || (a.acknowledged_at ? 'ack' : 'pending');
  let network = 0;
  let generation = 0;
  let data = null;

  function clear() {
    data = null;
    rows.replaceChildren();
    scroll.hidden = true;
    status.textContent = '';
  }

  function reset() {
    noticePanel.reset();
    generation++;
    network = 0;
    clear();
    box.hidden = true;
    box.open = false;
    query.value = '';
    filter.value = 'active';
    reload.disabled = false;
  }

  function render() {
    if (!data) return;
    const needle = query.value.trim().toLowerCase();
    const visible = data.filter(a => {
      const state = stateOf(a);
      const mode = filter.value;
      const show = mode === 'all' || state === mode || (mode === 'active' && !a.closed_at) ||
        (mode === 'other' && ['left','role_changed'].includes(state));
      return show && (a.node_uuid + ' ' + names[a.kind] + ' ' + a.kind).toLowerCase().includes(needle);
    });
    status.textContent = '未关闭 ' + data.filter(a => !a.closed_at).length + ' · 待确认 ' +
      data.filter(a => stateOf(a) === 'pending').length + ' · 当前显示 ' + visible.length + ' 条' +
      (data.length ? '' : '。暂无记录，请核对采样覆盖情况。');
    rows.replaceChildren();
    scroll.hidden = !visible.length;
    for (const a of visible) {
      const tr = el('tr');
      tr.appendChild(el('td', a.node_uuid));
      const kind = el('td', names[a.kind] || a.kind);
      kind.appendChild(el('div','最近异常快照 #' + a.last_snapshot + ' · ' + a.count + ' 项','muted'));
      tr.appendChild(kind);
      const times = el('td',fmtTime(a.first_seen));
      times.appendChild(el('div',fmtTime(a.last_seen)));
      tr.appendChild(times);
      const seconds = Math.max(0, Math.floor((Date.parse(a.last_seen) - Date.parse(a.first_seen))/1000));
      const span = a.hits === 1 ? '单次观测' : Math.floor(seconds/3600) + ' 小时 ' +
        Math.floor(seconds/60)%60 + ' 分 ' + seconds%60 + ' 秒';
      const duration = el('td',span);
      duration.appendChild(el('div',a.hits + ' 次异常采样','muted'));
      tr.appendChild(duration);
      const state = stateOf(a);
      const cell = el('td',states[state],state === 'pending' ? 'err' : '');
      if (a.closed_at) cell.appendChild(el('div',fmtTime(a.closed_at)));
      if (a.acknowledged_at) cell.appendChild(el('div',a.acknowledged_by + ' · ' + fmtTime(a.acknowledged_at),'muted'));
      if (state === 'pending') {
        const button = el('button','确认已阅');
        button.type = 'button';
        button.addEventListener('click', () => request(a));
        cell.appendChild(button);
      }
      tr.appendChild(cell);
      rows.appendChild(tr);
    }
  }

  async function request(alert) {
    if (!box.open || !network || selectedNetID !== network || !isOwnerAccount) return;
    const serial = ++generation;
    const stale = () => serial !== generation || selectedNetID !== network || !isOwnerAccount;
    const path = '/api/admin/fabric/networks/' + network + '/alerts';
    clear();
    reload.disabled = true;
    status.textContent = '正在读取告警…';
    try {
      if (alert) {
        await apiSend(path + '/' + alert.id + '/ack', 'POST', {last_snapshot:alert.last_snapshot});
        if (stale()) return;
      }
      const result = await apiGet(path);
      if (stale()) return;
      if (!Array.isArray(result) || result.some(a => a.network_id !== network)) throw Error();
      data = result;
      render();
    } catch (err) {
      if (stale()) return;
      clear();
      if (err.status === 401 || err.status === 403) {
        reset();
        setOrchMsg('无权查看告警，请核对登录状态与权限。',true);
        return;
      }
      status.textContent = err.status === 409 ? '告警状态已变化，请刷新后核对。' : '无法确认最新状态，请刷新告警。';
    } finally {
      if (!stale()) reload.disabled = false;
    }
  }

  filter.addEventListener('change',render);
  query.addEventListener('input',render);
  reload.addEventListener('click',() => request());
  box.addEventListener('toggle',() => { if (box.open) request(); });
  return {
    reset,
    open(net) { noticePanel.open(net); network = net.id; box.hidden = false; },
    refresh() { if (box.open) request(); else clear(); }
  };
})();

const noticePanel = (() => {
  const box = byId('noticeBox');
  const status = byId('noticeStatus');
  const button = byId('noticeSwitch');
  const code = byId('noticeCode');
  const otp = byId('noticeOTP');
  const refresh = byId('noticeRefresh');
  const rows = byId('noticeRows');
  const states = {pending:'待发送',sending:'已领取，尚无投递结果',accepted:'渠道已接受',failed:'渠道调用失败',
    unknown:'结果未知',overflow:'排队超限',unavailable:'渠道不可用或已切换',cancelled:'已取消',expired:'排队超时'};
  let network = 0;
  let serial = 0;
  let current = null;
  function clear() {
    current = null;
    rows.replaceChildren();
    code.hidden = button.hidden = true;
    otp.value = '';
  }
  function reset() {
    serial++;
    network = 0;
    clear();
    status.textContent = '';
    box.open = false;
    box.hidden = true;
    refresh.disabled = false;
  }
  async function request(update) {
    if (!isOwnerAccount || !network || network !== selectedNetID || refresh.disabled || (update && !current)) return;
    const generation = ++serial;
    const stale = () => serial !== generation || !isOwnerAccount || network !== selectedNetID;
    const path = '/api/admin/fabric/networks/' + network + '/notices';
    const data = current;
    const pin = update && !data.policy.enabled ? otp.value.trim() : '';
    clear();
    refresh.disabled = true;
    status.textContent = '正在读取通知状态…';
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(),30000);
    try {
      if (update) {
        await apiSend(path,'POST',{version:data.policy.version, enabled:!data.policy.enabled,
          channel:data.channel,channel_revision:data.channel_revision},pin,controller.signal);
        if (stale()) return;
      }
      const result = await apiGet(path,controller.signal);
      if (stale()) return;
      if (result?.policy?.network_id !== network || !Array.isArray(result.records) ||
          result.records.some(r => r.network_id !== network)) throw Error();
      current = result;
      const enabled = result.policy.enabled;
      status.textContent = '网络 #' + network + (enabled ? ' · 已启用' : ' · 未启用') +
        (result.channel ? ' · Hub 已注册渠道 ' + result.channel : ' · 全局通知未开启或渠道未注册。') +
        (result.channel && !result.channel_revision ? ' · 请先重新保存 Hub 渠道配置。' : '') +
        (result.changed ? ' · 渠道或配置版本已变化，请停用后重新授权。' : '');
      if (result.paused) status.textContent += ' · Hub 已暂停后台投递，保存快照不会新增排队通知。';
      button.hidden = !enabled && (result.paused || !result.channel || !result.channel_revision);
      button.textContent = enabled ? '停用并取消排队通知' : '授权发送告警与恢复通知';
      code.hidden = enabled || button.hidden;
      for (const r of result.records) {
        const label = r.pending_closure === 'unknown' ? '投递超时，结果未知，待关闭' :
          r.pending_closure === 'expired' ? '排队已逾期，待关闭' : (states[r.state] || '未知');
        rows.appendChild(el('li',fmtTime(r.created_at) + ' · 快照 #' + r.snapshot +
          ' · 新增 ' + r.opened + ' · 恢复 ' + r.cleared + ' · ' + label));
      }
    } catch (err) {
      if (stale()) return;
      clear();
      status.textContent = ({401:'请核对登录和动态码后刷新。',403:'需要 owner 登录会话。',
        409:'通知设置或渠道已变化，请刷新。'})[err.status] || '状态未确认，请刷新核对。';
    } finally {
      clearTimeout(timer);
      if (!stale()) refresh.disabled = false;
    }
  }
  box.addEventListener('toggle', () => { if (box.open) request(false); else otp.value = ''; });
  button.addEventListener('click',() => request(true));
  refresh.addEventListener('click',() => request(false));
  return {reset,open(net) { network = net.id; box.hidden = false; }};
})();
