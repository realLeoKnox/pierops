(function () {
  const statusBox = document.getElementById("statusBox");
  const tabEvents = document.getElementById("tabEvents");
  const tabRecordings = document.getElementById("tabRecordings");
  const eventsSection = document.getElementById("eventsSection");
  const recordingsSection = document.getElementById("recordingsSection");
  const eventRows = document.getElementById("eventRows");
  const eventSummary = document.getElementById("eventSummary");
  const recRows = document.getElementById("recRows");
  const playerBox = document.getElementById("playerBox");
  const playerTitle = document.getElementById("playerTitle");
  const replayScreen = document.getElementById("replayScreen");
  const speedSelect = document.getElementById("speedSelect");

  let offset = 0;
  const limit = 50;
  let totalEvents = 0;
  let currentEvents = [];
  let replayTimers = [];

  function setStatus(msg, isErr) {
    statusBox.textContent = msg;
    statusBox.className = "card " + (isErr ? "err" : "muted");
    statusBox.hidden = !msg;
  }

  async function apiGet(url) {
    const resp = await fetch(url, { credentials: "same-origin" });
    const body = await resp.json().catch(() => ({}));
    if (!resp.ok || body.status === "error") throw new Error(body.message || "HTTP " + resp.status);
    return body.status === "success" ? body.data : body;
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
  }

  function stripAnsi(s) {
    return s.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, "").replace(/\x1b\][^\x07]*\x07/g, "");
  }

  async function loadEvents() {
    setStatus("", false);
    const params = new URLSearchParams({ limit: String(limit), offset: String(offset) });
    for (const [id, key] of [["fActor", "actor"], ["fNode", "client_uuid"], ["fAction", "action"], ["fOutcome", "outcome"], ["fQuery", "q"]]) {
      const v = document.getElementById(id).value.trim();
      if (v) params.set(key, v);
    }
    try {
      const data = await apiGet("/api/admin/audit/events?" + params.toString());
      totalEvents = data.total || 0;
      clearEl(eventRows);
      const items = Array.isArray(data.items) ? data.items : [];
      if (items.length === 0) {
        const tr = document.createElement("tr");
        const td = document.createElement("td");
        td.colSpan = 6;
        td.className = "muted";
        td.textContent = "没有匹配的审计记录。";
        tr.appendChild(td);
        eventRows.appendChild(tr);
      } else {
        for (const ev of items) {
          const tr = document.createElement("tr");
          const detail = [ev.reason, ev.details].filter(Boolean).join(" · ");
          [new Date(ev.time).toLocaleString(), ev.actor || "-", ev.action || "-", ev.client_uuid || "-", ev.outcome || "-", detail || "-"].forEach((val, idx) => {
            const td = document.createElement("td");
            if (idx === 4) td.className = (val === "denied" || val === "error" || val === "timeout") ? "err" : "ok";
            td.textContent = val;
            tr.appendChild(td);
          });
          eventRows.appendChild(tr);
        }
      }
      eventSummary.textContent = "共 " + totalEvents + " 条，当前第 " + (offset + 1) + "–" + Math.min(offset + limit, totalEvents) + " 条";
    } catch (err) {
      setStatus("加载审计失败：" + err.message, true);
    }
  }

  function stopReplay() {
    for (const t of replayTimers) clearTimeout(t);
    replayTimers = [];
  }

  async function loadRecordings() {
    setStatus("", false);
    try {
      const data = await apiGet("/api/admin/audit/recordings?limit=50");
      clearEl(recRows);
      const items = Array.isArray(data.items) ? data.items : [];
      if (items.length === 0) {
        const tr = document.createElement("tr");
        const td = document.createElement("td");
        td.colSpan = 7;
        td.className = "muted";
        td.textContent = "暂无终端会话录制记录。打开一次 Web 终端后会自动生成。";
        tr.appendChild(td);
        recRows.appendChild(tr);
      } else {
        for (const rec of items) {
          const tr = document.createElement("tr");
          tr.className = "selectable";
          const statusTxt = rec.status + (rec.truncated ? " (已截断)" : "");
          [rec.id, new Date(rec.started_at).toLocaleString(), rec.actor || "-", rec.client_uuid || "-", (rec.duration_ms || 0) + " ms", String(rec.bytes || 0), statusTxt].forEach(val => {
            const td = document.createElement("td");
            td.textContent = val;
            tr.appendChild(td);
          });
          tr.addEventListener("click", () => openRecording(rec.id));
          recRows.appendChild(tr);
        }
      }
    } catch (err) {
      setStatus("加载录制列表失败：" + err.message, true);
    }
  }

  async function openRecording(id) {
    stopReplay();
    setStatus("", false);
    try {
      const detail = await apiGet("/api/admin/audit/recordings/" + encodeURIComponent(id));
      currentEvents = Array.isArray(detail.events) ? detail.events : [];
      const r = detail.recording || {};
      playerTitle.textContent = "回放 · " + id + "（节点 " + (r.client_uuid || "-") + " · " + currentEvents.length + " 帧" + (r.truncated ? " · 已按 4 MiB 截断" : "") + "）";
      playerBox.hidden = false;
      showAllFrames();
    } catch (err) {
      setStatus("加载录制详情失败：" + err.message, true);
    }
  }

  function showAllFrames() {
    stopReplay();
    let out = "";
    for (const ev of currentEvents) {
      if (ev.e === "o" && ev.d) out += stripAnsi(ev.d);
    }
    replayScreen.textContent = out || "(无输出)";
  }

  function playTimed() {
    stopReplay();
    replayScreen.textContent = "";
    const speed = Math.max(1, parseInt(speedSelect.value, 10) || 1);
    for (const ev of currentEvents) {
      if (ev.e !== "o" || !ev.d) continue;
      const delay = Math.min(60000, Math.floor((ev.t || 0) / speed));
      const timer = setTimeout(() => {
        replayScreen.textContent += stripAnsi(ev.d);
        replayScreen.scrollTop = replayScreen.scrollHeight;
      }, delay);
      replayTimers.push(timer);
    }
  }

  tabEvents.addEventListener("click", () => {
    stopReplay();
    tabEvents.classList.add("active");
    tabRecordings.classList.remove("active");
    eventsSection.hidden = false;
    recordingsSection.hidden = true;
    loadEvents();
  });
  tabRecordings.addEventListener("click", () => {
    tabRecordings.classList.add("active");
    tabEvents.classList.remove("active");
    eventsSection.hidden = true;
    recordingsSection.hidden = false;
    loadRecordings();
  });
  function buildFilterParams() {
    const params = new URLSearchParams();
    for (const [id, key] of [["fActor", "actor"], ["fNode", "client_uuid"], ["fAction", "action"], ["fOutcome", "outcome"], ["fQuery", "q"]]) {
      const v = document.getElementById(id).value.trim();
      if (v) params.set(key, v);
    }
    return params;
  }

  function exportEvents(format) {
    const params = buildFilterParams();
    params.set("format", format);
    window.location.href = "/api/admin/audit/events/export?" + params.toString();
  }

  async function pruneRecordings() {
    const days = parseInt(document.getElementById("pruneDaysInput").value, 10) || 30;
    const confirmVal = document.getElementById("pruneConfirmInput").value.trim();
    if (confirmVal !== "PRUNE") {
      setStatus("请在输入框中输入 PRUNE 以确认清理早于 " + days + " 天的历史录制（不可撤销）。", true);
      return;
    }
    setStatus("正在清理历史录制...", false);
    try {
      const resp = await fetch("/api/admin/audit/recordings/prune", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ older_than_days: days, confirm: confirmVal }),
      });
      const body = await resp.json().catch(() => ({}));
      if (!resp.ok || body.status === "error") throw new Error(body.message || "HTTP " + resp.status);
      const d = body.data || {};
      document.getElementById("pruneConfirmInput").value = "";
      setStatus("清理完成：删除记录 " + (d.deleted_rows || 0) + " 条，文件 " + (d.deleted_files || 0) + " 个，释放 " + (d.freed_bytes || 0) + " 字节。", false);
      await loadRecordings();
    } catch (err) {
      setStatus("清理失败：" + err.message, true);
    }
  }

  document.getElementById("searchBtn").addEventListener("click", () => { offset = 0; loadEvents(); });
  document.getElementById("exportCsvBtn").addEventListener("click", () => exportEvents("csv"));
  document.getElementById("exportJsonBtn").addEventListener("click", () => exportEvents("json"));
  document.getElementById("pruneBtn").addEventListener("click", pruneRecordings);
  document.getElementById("prevPage").addEventListener("click", () => { offset = Math.max(0, offset - limit); loadEvents(); });
  document.getElementById("nextPage").addEventListener("click", () => { if (offset + limit < totalEvents) { offset += limit; loadEvents(); } });
  document.getElementById("reloadRecsBtn").addEventListener("click", loadRecordings);
  document.getElementById("playBtn").addEventListener("click", playTimed);
  document.getElementById("stopBtn").addEventListener("click", stopReplay);
  document.getElementById("showAllBtn").addEventListener("click", showAllFrames);

  loadEvents();
})();
