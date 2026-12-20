'use strict';

const patrolNotReady = '星型计划未就绪，请预览计划并核对核心、边缘成员、公钥和核心端点。';
const patrolSizeHint = count => count < 2 ? '巡检至少需要一个核心和一个边缘成员。' :
  count > 256 ? '成员超过 256 个，无法启动巡检。' : '';

// Keep the schedule in the foreground owner session. Every read and write
// goes through the same authenticated endpoints as manual inspection.
patrolPanel = (() => {
  const box = byId('patrolBox');
  const interval = byId('patrolInterval');
  const rounds = byId('patrolRounds');
  const start = byId('patrolStart');
  const stop = byId('patrolStop');
  const status = byId('patrolStatus');
  const log = byId('patrolLog');
  let target = null;
  let active = null;

  function record(message) {
    log.prepend(el('li', fmtTime(new Date().toISOString()) + ' · ' + message));
    while (log.children.length > 30) log.lastElementChild.remove();
  }

  function controls() {
    interval.disabled = rounds.disabled = !!active;
    start.disabled = !!active || !target || !!patrolSizeHint(target.members.length);
    stop.hidden = !active;
  }

  function finish(message) {
    if (!active) return;
    clearTimeout(active.timer);
    if (active.saving) message += ' 已提交的保存可能完成，请刷新历史核实。';
    active = null;
    status.textContent = message;
    record(message);
    controls();
  }

  function halt() {
    if (!active) return;
    const pending = batch?.patrol && !batch.finished;
    finish('巡检已停止。');
    if (pending) clearInspection();
  }

  function reset() {
    halt();
    target = null;
    box.hidden = true;
    box.open = false;
    log.replaceChildren();
    status.textContent = '';
    byId('patrolTarget').textContent = '';
    controls();
  }

  function open(net, members, epoch) {
    reset();
    if (!isOwnerAccount || !members.length || net.id !== selectedNetID) return;
    target = {net, members, epoch};
    byId('patrolTarget').textContent = net.name + ' · rev ' + net.revision + ' · ' + members.length + ' 个成员';
    status.textContent = patrolSizeHint(members.length) || '未启动';
    box.hidden = false;
    controls();
  }

  function eligible(plan) {
    return active === plan && !document.hidden && isOwnerAccount && !submitting && !review &&
      target === plan.target && target.net.id === selectedNetID && target.epoch === networkEpoch;
  }

  async function tick(plan) {
    if (active !== plan) return;
    if (!eligible(plan)) {
      halt();
      return;
    }
    if (plan.round === 0) {
      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), 15000);
      status.textContent = '正在检查星型计划…';
      try {
        const net = plan.target.net;
        const preview = await apiGet('/api/admin/fabric/networks/' + net.id + '/plan',controller.signal);
        if (active !== plan) return;
        if (preview?.network_id !== net.id || preview.base_revision !== net.revision) {
          finish('网络版本已变化，请刷新后重试。');
          return;
        }
        if (preview.ready !== true) {
          finish(patrolNotReady);
          return;
        }
      } catch {
        if (active === plan) finish('无法确认星型计划，请刷新后重试。');
        return;
      } finally {
        clearTimeout(timeout);
      }
    }
    if (!eligible(plan) || (batch && !batch.finished) || !historyPanel.ready()) {
      finish('页面状态变化或正在执行其他任务，巡检已停止。');
      return;
    }
    const {net, members, epoch} = plan.target;
    const label = '第 ' + (++plan.round) + '/' + plan.limit + ' 轮';
    status.textContent = label + ' · 正在核对…';
    record(label + ' 开始');
    try {
      const run = await inspectNetwork(net, members, epoch, true);
      if (active !== plan) return;
      if (!eligible(plan) || !run?.finished || batch !== run) {
        finish(label + ' 未能完成核对，巡检已停止。');
        return;
      }
      run.references = run.items.filter(item => item.data).map(item => item.data.sample_ref);
      if (!run.references.length || run.references.some(ref => !ref)) {
        finish(label + ' 无有效采样或引用不完整，未保存，巡检已停止。');
        return;
      }
      plan.saving = true;
      status.textContent = label + ' · 正在保存快照…';
      const saved = await historyPanel.captureRun(run);
      if (active !== plan) return;
      plan.saving = false;
      if (!saved) {
        finish(label + ' 未确认保存结果，巡检已停止。请刷新历史核实。');
        return;
      }
      const t = run.totals;
      record(label + ' 快照 #' + saved.id + ' · 采样 ' + saved.samples + '/' + saved.members +
        ' · 一致 ' + t.aligned + ' · 差异 ' + t.drift + ' · 待核实 ' + t.review + ' · 未知 ' + t.unknown);
      if (saved.refreshFailed) {
        finish('快照已保存，但未能刷新历史。巡检已停止。');
        return;
      }
      if (plan.round === plan.limit) {
        finish('已完成 ' + plan.round + ' 轮巡检。');
        return;
      }
      if (!eligible(plan)) {
        finish('页面状态变化，巡检已停止。');
        return;
      }
      status.textContent = label + ' 已完成 · 下一轮 ' + fmtTime(new Date(Date.now() + plan.delay).toISOString());
      plan.timer = setTimeout(() => tick(plan), plan.delay);
    } catch {
      if (active === plan) {
        finish(label + ' 执行异常，巡检已停止。');
        if (batch?.patrol && !batch.finished) clearInspection();
      }
    }
  }

  start.addEventListener('click', () => {
    const minutes = Number(interval.value);
    const limit = Number(rounds.value);
    if (start.disabled || active || !target || ![5,15,30,60].includes(minutes) || ![2,4,8,12].includes(limit)) return;
    active = {target, delay:minutes*60000, limit, round:0};
    controls();
    tick(active);
  });
  stop.addEventListener('click', halt);
  document.addEventListener('visibilitychange', () => { if (document.hidden) halt(); });
  window.addEventListener('pagehide', halt);
  return {open, reset, halt, interrupt:() => finish('核对已中断或切换为手动操作，巡检已停止。')};
})();

function pendingPatrolLabel(reason) {
  if (reason === 'interrupted') return '执行期限已过，待标记中断';
  if (reason === 'expired') return '等待已逾期，待关闭';
  return '';
}

schedulePanel = (() => {
  const box = byId('scheduleBox');
  const status = byId('scheduleStatus');
  const setup = byId('scheduleSetup');
  const otp = byId('scheduleOTP');
  const refresh = byId('scheduleRefresh');
  const stop = byId('scheduleStop');
  const runs = byId('scheduleRuns');
  const outcomes = {completed:'采样完整', partial:'部分采样', cancelled:'已停用',
    interrupted:'执行中断', expired:'计划逾期', stale:'网络版本变化', unavailable:'未取得有效采样',
    denied:'授权失效', not_saved:'未能保存'};
  let generation = 0;
  let target = null;
  let plan = null;
  let members = 0;

  function clear() {
    plan = null;
    setup.hidden = stop.hidden = true;
    runs.replaceChildren();
    otp.value = '';
  }

  function reset() {
    generation++;
    target = null;
    clear();
    box.open = false;
    box.hidden = true;
    refresh.disabled = false;
    status.textContent = byId('scheduleTarget').textContent = '';
  }

  function open(net,count) {
    reset();
    if (!isOwnerAccount || selectedNetID !== net.id) return;
    target = net;
    members = count;
    byId('scheduleTarget').textContent = net.name + ' · rev ' + net.revision + ' · ' + count + ' 个成员';
    box.hidden = false;
  }

  async function request(enabled) {
    if (!target || !isOwnerAccount || selectedNetID !== target.id || refresh.disabled) return;
    const updating = typeof enabled === 'boolean';
    if (updating && (!plan || enabled === (plan.remaining > 0) || (enabled && setup.hidden))) return;
    const rounds = Number(byId('scheduleRounds').value);
    if (enabled && (!Number.isInteger(rounds) || rounds < 1 || rounds > 12)) {
      status.textContent = '请输入 1 到 12 的整数轮数。';
      return;
    }
    const net = target;
    const path = '/api/admin/fabric/networks/' + net.id + '/patrol';
    const serial = ++generation;
    const stale = () => generation !== serial || !isOwnerAccount || selectedNetID !== net.id;
    const version = plan?.version;
    const code = enabled ? otp.value.trim() : '';
    clear();
    refresh.disabled = true;
    status.textContent = '正在读取计划…';
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(),30000);
    try {
      if (updating) {
        await apiSend(path,'POST',{version, enabled, base_revision:net.revision,
          minutes:Number(byId('scheduleMinutes').value), rounds:enabled ? rounds : 0},code,controller.signal);
        if (stale()) return;
      }
      const result = await apiGet(path,controller.signal);
      if (stale()) return;
      const p = result?.plan;
      if (p?.network_id !== net.id || !Array.isArray(result.runs) ||
          result.runs.some(r => r.network_id !== net.id)) throw Error();
      plan = p;
      const active = p.remaining > 0;
      stop.hidden = !active;
      setup.hidden = result.paused || active || !!patrolSizeHint(members);
      const pending = pendingPatrolLabel(result.pending_closure);
      const timing = pending || (p.running ? '已领取 #' + p.running :
        p.next ? '最早执行 ' + fmtTime(new Date(p.next * 1000).toISOString()) : '暂无执行时间');
      status.textContent = active ? '计划 rev ' + p.revision + ' · 每 ' + p.minutes + ' 分钟 · 剩余 ' +
        p.remaining + ' 轮（含已领取） · ' + timing :
        (patrolSizeHint(members) || '未启用。首次将在下一次可用的调度周期运行。');
      if (result.paused) status.textContent = 'Hub 已暂停后台执行。' +
        (active ? '保留计划，剩余 ' + p.remaining + ' 轮，可停用。' : '未启用计划。');
      if (result.paused && pending) status.textContent += ' ' + pending + '。';
      for (const r of result.runs) {
        const label = r.outcome === 'running' ?
          ((r.id === p.running && pending) || '已领取，尚无完成记录') : (outcomes[r.outcome] || '未知');
        runs.appendChild(el('li','#' + r.id + ' · rev ' + r.revision + ' · ' + fmtTime(r.started) +
          (r.finished ? ' → ' + fmtTime(r.finished) : '') + ' · ' + label +
          (r.snapshot ? ' · 快照 #' + r.snapshot + ' · 采样 ' + r.samples + '/' + r.members : '')));
      }
    } catch (err) {
      if (stale()) return;
      clear();
      status.textContent = ({401:'请核对登录与动态码后刷新。',403:'仅允许 owner 登录会话管理后台巡检。',
        409:'计划、网络版本或范围有变化，请刷新核对。',422:patrolNotReady})[err.status] || '结果未确认，请刷新计划核实。';
    } finally {
      clearTimeout(timeout);
      if (!stale()) refresh.disabled = false;
    }
  }
  box.addEventListener('toggle', () => { if (box.open) request(); else otp.value = ''; });
  refresh.addEventListener('click', () => request());
  byId('scheduleStart').addEventListener('click', () => request(true));
  stop.addEventListener('click', () => request(false));
  return {open,reset};
})();
