'use strict';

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
    start.disabled = !!active || !target || target.members.length > 256;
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
    status.textContent = members.length > 256 ? '成员超过采样缓存上限，无法启动。' : '未启动';
    box.hidden = false;
    controls();
  }

  function eligible(plan) {
    return active === plan && !document.hidden && isOwnerAccount && !submitting && !review &&
      target === plan.target && target.net.id === selectedNetID && target.epoch === networkEpoch;
  }

  async function tick(plan) {
    if (active !== plan) return;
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
