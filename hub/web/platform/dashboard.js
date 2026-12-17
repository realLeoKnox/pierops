(function () {
  const statusBox = document.getElementById("statusBox");
  const roleBadge = document.getElementById("roleBadge");
  const navAccess = document.getElementById("navAccess");
  const navAudit = document.getElementById("navAudit");
  const nodeRows = document.getElementById("nodeRows");
  const autoRefresh = document.getElementById("autoRefresh");
  let timer = null;

  function setStatus(msg, isErr) {
    statusBox.textContent = msg;
    statusBox.className = "card " + (isErr ? "err" : "muted");
    statusBox.hidden = !msg;
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
  }

  function fmtBytes(b) {
    if (!b || b <= 0) return "0 B";
    const units = ["B", "KiB", "MiB", "GiB", "TiB"];
    let i = 0;
    let v = b;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return v.toFixed(v >= 10 || i === 0 ? 0 : 1) + " " + units[i];
  }

  function meterCell(label, pct) {
    const td = document.createElement("td");
    const txt = document.createElement("div");
    txt.textContent = label;
    const bar = document.createElement("div");
    bar.className = "bar";
    const fill = document.createElement("span");
    fill.style.width = Math.max(0, Math.min(100, pct)) + "%";
    bar.appendChild(fill);
    td.appendChild(txt);
    td.appendChild(bar);
    return td;
  }

  async function loadSummary() {
    try {
      const resp = await fetch("/api/admin/dashboard/summary", { credentials: "same-origin" });
      const body = await resp.json().catch(() => ({}));
      if (!resp.ok || body.status === "error") throw new Error(body.message || "HTTP " + resp.status);
      const d = body.data || {};
      roleBadge.textContent = "角色：" + (d.role || "unknown");
      if (d.role === "owner") {
        navAccess.hidden = false;
        navAudit.hidden = false;
      }
      document.getElementById("kTotal").textContent = String(d.total_nodes || 0);
      document.getElementById("kOnline").textContent = String(d.online_nodes || 0);
      document.getElementById("kOffline").textContent = String(d.offline_nodes || 0);
      document.getElementById("kReady").textContent = String(d.ed25519_ready || 0);
      document.getElementById("kKey").textContent = d.hub_key_id || "-";

      clearEl(nodeRows);
      const nodes = Array.isArray(d.nodes) ? d.nodes : [];
      if (nodes.length === 0) {
        const tr = document.createElement("tr");
        const td = document.createElement("td");
        td.colSpan = 8;
        td.className = "muted";
        td.textContent = "暂无可见节点。";
        tr.appendChild(td);
        nodeRows.appendChild(tr);
      } else {
        const opsCaps = new Set(["file.read", "file.write", "docker.read", "docker.write", "network.read", "network.interface.write", "network.key.rotate", "command.exec", "terminal.open"]);
        for (const n of nodes) {
          const tr = document.createElement("tr");

          const tdName = document.createElement("td");
          const strong = document.createElement("strong");
          strong.textContent = (n.region ? n.region + " " : "") + (n.name || n.uuid);
          const sub = document.createElement("div");
          sub.className = "muted";
          sub.style.fontSize = "12px";
          sub.textContent = (n.os || "-") + " · " + (n.arch || "-") + " · " + (n.version || "-");
          tdName.appendChild(strong);
          tdName.appendChild(sub);
          tr.appendChild(tdName);

          const tdOnline = document.createElement("td");
          const p = document.createElement("span");
          p.className = "pill " + (n.online ? "ok" : "off");
          p.textContent = n.online ? "在线" : "离线";
          tdOnline.appendChild(p);
          tr.appendChild(tdOnline);

          tr.appendChild(meterCell((n.cpu_usage || 0).toFixed(1) + "% (" + (n.cpu_cores || 0) + "c)", n.cpu_usage || 0));
          const memPct = n.mem_total > 0 ? (n.mem_used / n.mem_total) * 100 : 0;
          tr.appendChild(meterCell(fmtBytes(n.mem_used) + " / " + fmtBytes(n.mem_total), memPct));
          const diskPct = n.disk_total > 0 ? (n.disk_used / n.disk_total) * 100 : 0;
          tr.appendChild(meterCell(fmtBytes(n.disk_used) + " / " + fmtBytes(n.disk_total), diskPct));

          const tdNet = document.createElement("td");
          tdNet.textContent = fmtBytes(n.net_up) + "/s / " + fmtBytes(n.net_down) + "/s";
          tr.appendChild(tdNet);

          const tdCaps = document.createElement("td");
          const pol = document.createElement("span");
          pol.className = "pill " + (n.policy_version === 3 && n.key_matches_hub ? "ok" : "warn");
          pol.textContent = n.policy_version ? "v" + n.policy_version + (n.key_matches_hub ? " ✓" : " 密钥不匹配") : "无策略";
          tdCaps.appendChild(pol);
          for (const cap of (n.capabilities || [])) {
            if (!opsCaps.has(cap)) continue;
            const c = document.createElement("span");
            c.className = "pill";
            c.textContent = cap;
            tdCaps.appendChild(c);
          }
          tr.appendChild(tdCaps);

          const tdLinks = document.createElement("td");
          const aOps = document.createElement("a");
          aOps.href = "/api/admin/ops/ui";
          aOps.textContent = "运维";
          aOps.style.color = "var(--accent)";
          aOps.style.marginRight = "8px";
          const aDkr = document.createElement("a");
          aDkr.href = "/api/admin/docker/ui";
          aDkr.textContent = "Docker";
          aDkr.style.color = "var(--accent)";
          aDkr.style.marginRight = "8px";
          const aFab = document.createElement("a");
          aFab.href = "/api/admin/fabric/ui?node=" + encodeURIComponent(n.uuid);
          aFab.textContent = "Fabric";
          aFab.style.color = "var(--accent)";
          tdLinks.appendChild(aOps);
          tdLinks.appendChild(aDkr);
          tdLinks.appendChild(aFab);
          tr.appendChild(tdLinks);

          nodeRows.appendChild(tr);
        }
      }
      setStatus("", false);
    } catch (err) {
      setStatus("加载总览失败：" + err.message, true);
    }
  }

  function schedule() {
    if (timer) clearInterval(timer);
    if (autoRefresh.checked) {
      timer = setInterval(loadSummary, 5000);
    }
  }

  document.getElementById("refreshBtn").addEventListener("click", loadSummary);
  autoRefresh.addEventListener("change", schedule);
  loadSummary();
  schedule();
})();

(() => {
  const el = name => document.getElementById('factor' + name);
  const dialog = el('Dialog');
  const message = text => { el('Message').textContent = text; };
  let generation = 0, binding = '', url = '', timer;
  const request = (path, headers = {}, body = {}) => fetch('/api/admin/2fa/' + path, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { 'Content-Type': 'application/json', ...headers },
    body: JSON.stringify(body)
  });
  function cancel(id) {
    if (id) request('cancel', {'X-Binding-ID': id}).catch(() => {});
  }
  function clear() {
    generation++;
    clearTimeout(timer);
    cancel(binding);
    binding = '';
    el('Image').removeAttribute('src');
    if (url) URL.revokeObjectURL(url);
    url = '';
    el('Password').value = el('Code').value = '';
    el('Start').hidden = el('Verify').hidden = true;
    el('Generate').disabled = el('Enable').disabled = false;
    el('Account').textContent = '';
    message('');
  }
  function close() {
    clear();
    dialog.close();
  }
  el('Close').onclick = close;
  dialog.oncancel = close;
  window.addEventListener('pagehide', close);
  el('Open').onclick = async () => {
    clear();
    const current = generation;
    dialog.showModal();
    message('正在核对账号…');
    try {
      const res = await fetch('/api/admin/2fa/status', {cache:'no-store'});
      const {data} = await res.json();
      if (generation !== current) return;
      if (!res.ok || typeof data?.enabled !== 'boolean') throw Error();
      el('Account').textContent = data.username;
      message(data.enabled ? '已启用双重验证。已有绑定受保护。' : '尚未启用。绑定需要本地账号密码。');
      el('Start').hidden = data.enabled;
    } catch {
      if (generation === current) message('无法核对账号，请重新登录。');
    }
  };
  el('Generate').onclick = async () => {
    const password = el('Password').value;
    el('Password').value = '';
    if (!password) return message('请输入当前密码。');
    const current = generation;
    el('Generate').disabled = true;
    try {
      const res = await request('generate', {}, {password});
      const id = res.headers.get('X-Binding-ID');
      if (!res.ok || !id || res.headers.get('Content-Type') !== 'image/png') {
        throw Error(res.status === 429 ? '尝试过多，请稍后重试。' : '验证未通过，请核对密码与绑定状态。');
      }
      const image = await res.blob();
      if (current !== generation) return cancel(id);
      binding = id;
      url = URL.createObjectURL(image);
      el('Image').src = url;
      el('Start').hidden = true;
      el('Verify').hidden = false;
      message('等待验证器确认');
      timer = setTimeout(() => {
        clear();
        message('二维码已过期，请关闭后重新开始。');
      }, 300000);
    } catch (err) {
      if (current === generation) message(err.message);
    } finally {
      if (current === generation) el('Generate').disabled = false;
    }
  };
  el('Enable').onclick = async () => {
    const code = el('Code').value.trim();
    el('Code').value = '';
    if (!binding || !/^\d{6}$/.test(code)) return message('请输入六位验证码。');
    const current = generation;
    el('Enable').disabled = true;
    try {
      const res = await request('enable', {'X-Binding-ID':binding, 'X-2FA-Code':code});
      const result = await res.json();
      if (generation !== current) return;
      if (res.status === 401) {
        message('验证码无效或已过期。连续失败五次请重新绑定。');
        return;
      }
      if (!res.ok || result.status !== 'success') throw Error();
      binding = '';
      clear();
      message('已启用双重验证。请保留验证器，下次密码登录时需要验证码。');
    } catch {
      if (generation === current) {
        clear();
        message('绑定结果未确认，请关闭后重新核对状态。');
      }
    } finally {
      if (generation === current) el('Enable').disabled = false;
    }
  };
})();
