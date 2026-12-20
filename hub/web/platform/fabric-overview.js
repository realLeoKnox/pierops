'use strict';

overviewPanel = (() => {
  const box = byId('overviewBox');
  const status = byId('overviewStatus');
  const rows = byId('overviewRows');
  const scroll = byId('overviewScroll');
  const query = byId('overviewSearch');
  const filter = byId('overviewFilter');
  const refresh = byId('overviewRefresh');
  const outcomes = {completed:'完整',partial:'部分采样',running:'已领取，尚无完成记录',interrupted:'中断',
    cancelled:'已停用',expired:'逾期',stale:'版本变化',unavailable:'无采样',denied:'授权失效',not_saved:'保存失败'};
  let response = null;
  let serial = 0;
  let ready = false;

  function invalidate() {
    serial++;
    response = null;
    ready = false;
    refresh.disabled = true;
    rows.replaceChildren();
    scroll.hidden = true;
    status.textContent = '';
  }

  const coverage = n => !n.evidence || n.evidence.revision !== n.revision ||
    n.evidence.samples !== n.members || n.evidence.members !== n.members;
  const patrol = n => !!n.pending_closure || (n.remaining > 0 && n.plan_revision !== n.revision) ||
    (n.last_run && !['completed','cancelled','running'].includes(n.last_run.outcome));
  const filters = {all:() => true, alerts:n => n.unread > 0, coverage, patrol, delivery:n => n.delivery_issues > 0};

  async function locate(n, section) {
    if (!isOwnerAccount || !response || !response.networks.includes(n)) return;
    if (!fabricNetworks.some(f => f.id === n.network_id && f.revision === n.revision)) {
      setOrchMsg('网络列表或版本已变化，请刷新网络。',true);
      return;
    }
    if (selectedNetID !== n.network_id) {
      if (submitting || review) {
        setOrchMsg('请先完成或关闭当前操作。',true);
        return;
      }
      selectedNetID = n.network_id;
      byId('netSelect').value = String(selectedNetID);
      byId('planBox').hidden = true;
      await loadSelectedNetworkDetails();
    }
    if (!isOwnerAccount || selectedNetID !== n.network_id) return;
    const target = byId(section);
    if (target.hidden) return setOrchMsg('详情尚未就绪，请刷新网络。',true);
    target.open = true;
    target.scrollIntoView({block:'nearest'});
  }

  function render() {
    if (!response || !isOwnerAccount) return;
    const all = response.networks;
    const term = query.value.trim().toLowerCase();
    const shown = all.filter(n => filters[filter.value](n) && (n.name + ' #' + n.network_id).toLowerCase().includes(term));
    shown.sort((a,b) => b.unread-a.unread || b.delivery_issues-a.delivery_issues || a.network_id-b.network_id);
    status.textContent = fmtTime(response.as_of) + ' · 显示 ' + shown.length + '/' + all.length +
      ' 个网络 · 全部待确认 ' + all.reduce((sum,n) => sum+n.unread,0) + ' 条 · 采样不足 ' + all.filter(coverage).length + ' 个网络';
    if (response.paused) status.textContent += ' · Hub 后台巡检和通知已暂停，下表展示保留的配置和历史。';
    rows.replaceChildren();
    scroll.hidden = !shown.length;
    for (const n of shown) {
      const tr = el('tr');
      const cell = (text,detail,warn) => {
        const td = el('td',text,warn ? 'err' : '');
        if (detail) td.appendChild(el('div',detail,'muted'));
        tr.appendChild(td);
      };
      const e = n.evidence;
      cell('#' + n.network_id + ' · ' + n.name,'rev ' + n.revision + ' · ' + n.members + ' 名成员');
      cell(e ? e.samples + '/' + e.members + ' · rev ' + e.revision : '暂无采样',
        e ? fmtTime(e.created_at) : '',coverage(n));
      cell(n.active + ' 条','待确认 ' + n.unread,n.unread);
      cell(n.remaining ? '剩余 ' + n.remaining + ' 轮' : '未启用',
        pendingPatrolLabel(n.pending_closure) || (n.remaining && n.plan_revision !== n.revision ? '计划版本已过期' :
          n.last_run ? '最近 · ' + (outcomes[n.last_run.outcome] || '未知') : '无记录'),patrol(n));
      cell(n.notices ? '已启用' : '未启用','待发送或在途 ' + n.queued + ' · 异常 ' + n.delivery_issues,n.delivery_issues);
      const links = el('td');
      const group = el('div',null,'row');
      for (const [name,section] of [['告警','alertBox'],['快照','historyBox'],['巡检','scheduleBox'],['通知','noticeBox']]) {
        const button = el('button',name);
        button.type = 'button';
        button.addEventListener('click',() => locate(n,section));
        group.appendChild(button);
      }
      links.appendChild(group);
      tr.appendChild(links);
      rows.appendChild(tr);
    }
  }

  async function load() {
    if (!isOwnerAccount || !ready || !box.open || refresh.disabled) return;
    const generation = ++serial;
    refresh.disabled = true;
    response = null;
    rows.replaceChildren();
    scroll.hidden = true;
    status.textContent = '正在读取 Hub 记录…';
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(),15000);
    try {
      const result = await apiGet('/api/admin/fabric/overview',controller.signal);
      if (generation !== serial || !isOwnerAccount) return;
      if (!Array.isArray(result?.networks) || !result.as_of) throw Error();
      response = result;
      render();
    } catch {
      if (generation === serial) status.textContent = '总览暂不可用，请核对权限并刷新。';
    } finally {
      clearTimeout(timer);
      if (generation === serial) refresh.disabled = false;
    }
  }
  filter.addEventListener('change',render);
  query.addEventListener('input',render);
  box.addEventListener('toggle',() => { if (box.open) load(); });
  refresh.addEventListener('click',load);
  return {invalidate, ready() { ready = true; refresh.disabled = false; load(); }};
})();
