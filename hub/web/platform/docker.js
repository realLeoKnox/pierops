(function () {
  const nodeSelect = document.getElementById("nodeSelect");
  const showAll = document.getElementById("showAll");
  const refreshBtn = document.getElementById("refreshBtn");
  const statusBox = document.getElementById("statusBox");
  const infoCard = document.getElementById("infoCard");
  const infoGrid = document.getElementById("infoGrid");
  const listCard = document.getElementById("listCard");
  const containerRows = document.getElementById("containerRows");
  const detailCard = document.getElementById("detailCard");
  const detailTitle = document.getElementById("detailTitle");
  const inspectPre = document.getElementById("inspectPre");
  const statsPre = document.getElementById("statsPre");
  const logsPre = document.getElementById("logsPre");
  const logsHeading = document.getElementById("logsHeading");
  const tailInput = document.getElementById("tailInput");
  const reloadDetailBtn = document.getElementById("reloadDetailBtn");
  const modeBadge = document.getElementById("modeBadge");
  const writeBox = document.getElementById("writeBox");
  const writeStatus = document.getElementById("writeStatus");
  const confirmIdInput = document.getElementById("confirmIdInput");
  const writeReasonInput = document.getElementById("writeReasonInput");
  const startBtn = document.getElementById("startBtn");
  const restartBtn = document.getElementById("restartBtn");
  const stopBtn = document.getElementById("stopBtn");

  let selectedContainer = "";
  let dockerNodes = [];
  let listing = 0, selection = 0, detail = 0;
  const code = document.getElementById("sensitiveCode");

  function resetAction() {
    selection++;
    detail++;
    confirmIdInput.value = writeReasonInput.value = code.value = "";
    writeStatus.textContent = "";
    startBtn.disabled = stopBtn.disabled = restartBtn.disabled = false;
  }

  function canWriteDocker(uuid) {
    return dockerNodes.some(n => n.uuid === uuid && n.actions?.includes("docker.write"));
  }

  function setStatus(msg, isError) {
    statusBox.textContent = msg;
    statusBox.className = "card " + (isError ? "err" : "muted");
    statusBox.hidden = !msg;
  }

  async function apiGet(url) {
    const resp = await fetch(url, { credentials: "same-origin" });
    const body = await resp.json().catch(() => ({}));
    if (!resp.ok || body.status === "error") {
      throw new Error(body.message || "HTTP " + resp.status);
    }
    return body.status === "success" ? body.data : body;
  }

  function clearChildren(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
  }

  function addStat(label, value) {
    const box = document.createElement("div");
    box.className = "stat";
    const k = document.createElement("div");
    k.className = "k";
    k.textContent = label;
    const v = document.createElement("div");
    v.className = "v";
    v.textContent = String(value);
    box.appendChild(k);
    box.appendChild(v);
    infoGrid.appendChild(box);
  }

  function formatPorts(ports) {
    if (!Array.isArray(ports) || ports.length === 0) return "-";
    return ports.map(p => (p.public_port ? p.public_port + "->" : "") + p.private_port + "/" + p.type).join(", ");
  }

  async function loadNodes() {
    setStatus("正在加载节点列表...", false);
    try {
      const data = await apiGet("/api/admin/access/capabilities");
      clearChildren(nodeSelect);
      const list = (data.nodes || []).filter(n => n.modules?.includes("docker"));
      dockerNodes = list;
      if (list.length === 0) {
        setStatus("当前账户没有可见节点。", false);
        return;
      }
      for (const n of list) {
        const opt = document.createElement("option");
        opt.value = n.uuid;
        opt.textContent = (n.name || n.uuid) + " (" + n.uuid.slice(0, 8) + ")";
        nodeSelect.appendChild(opt);
      }
      const preferred = new URLSearchParams(location.search).get("node");
      if (preferred && !list.some(n => n.uuid === preferred)) {
        nodeSelect.value = "";
        setStatus("指定节点不在当前 Docker 范围内。", true);
        return;
      }
      if (preferred) nodeSelect.value = preferred;
      await loadDocker();
    } catch (err) {
      setStatus("加载节点失败：" + err.message, true);
    }
  }

  async function loadDocker() {
    const uuid = nodeSelect.value;
    if (!uuid) return;
    const request = ++listing;
    resetAction();
    selectedContainer = "";
    clearChildren(containerRows);
    inspectPre.textContent = statsPre.textContent = logsPre.textContent = "";
    detailCard.hidden = true;
    infoCard.hidden = true;
    listCard.hidden = true;
    setStatus("正在通过 Agent 读取节点 Docker 只读信息...", false);
    try {
      const [info, containers] = await Promise.all([
        apiGet("/api/admin/client/" + encodeURIComponent(uuid) + "/docker/info"),
        apiGet("/api/admin/client/" + encodeURIComponent(uuid) + "/docker/containers?all=" + (showAll.checked ? "true" : "false")),
      ]);
      if (request !== listing) return;
      clearChildren(infoGrid);
      addStat("Engine", info.engine_version || "-");
      addStat("API", info.api_version || "-");
      addStat("运行中 / 总数", (info.containers_running || 0) + " / " + (info.containers_total || 0));
      addStat("已停止", info.containers_stopped || 0);
      addStat("镜像数", info.images || 0);
      addStat("系统 / 架构", (info.os || "-") + " / " + (info.arch || "-"));
      infoCard.hidden = false;

      clearChildren(containerRows);
      const list = Array.isArray(containers) ? containers : [];
      if (list.length === 0) {
        const tr = document.createElement("tr");
        const td = document.createElement("td");
        td.colSpan = 5;
        td.className = "muted";
        td.textContent = "该节点没有符合条件的容器。";
        tr.appendChild(td);
        containerRows.appendChild(tr);
      } else {
        for (const c of list) {
          const tr = document.createElement("tr");
          tr.className = "selectable";
          tr.dataset.id = c.short_id || c.id;
          const name = Array.isArray(c.names) && c.names.length ? c.names.join(", ") : c.short_id;
          const cells = [name, c.short_id || c.id, c.image || "-", "", formatPorts(c.ports)];
          cells.forEach((txt, idx) => {
            const td = document.createElement("td");
            if (idx === 3) {
              const pill = document.createElement("span");
              pill.className = "pill " + (c.state === "running" ? "running" : "other");
              pill.textContent = c.status || c.state || "-";
              td.appendChild(pill);
            } else {
              td.textContent = txt;
            }
            tr.appendChild(td);
          });
          tr.addEventListener("click", () => request === listing && selectContainer(tr, c.short_id || c.id, name));
          containerRows.appendChild(tr);
        }
      }
      listCard.hidden = false;
      setStatus("", false);
    } catch (err) {
      if (request !== listing) return;
      setStatus("读取失败：" + err.message, true);
    }
  }

  async function selectContainer(rowEl, id, name) {
    for (const r of containerRows.querySelectorAll("tr.selected")) r.classList.remove("selected");
    if (rowEl) rowEl.classList.add("selected");
    resetAction();
    selectedContainer = id;
    detailTitle.textContent = "容器详情 · " + name + " (" + id + ")";
    const writable = canWriteDocker(nodeSelect.value);
    writeBox.hidden = !writable;
    modeBadge.textContent = writable ? "只读 + 受控启停（docker.write · 二次确认）" : "仅只读（docker.read · Ed25519 票据）";

    detailCard.hidden = false;
    await loadContainerDetail();
  }

  async function runLifecycleAction(action) {
    const uuid = nodeSelect.value;
    if (!uuid || !selectedContainer) return;
    if (startBtn.disabled || !canWriteDocker(uuid)) return;
    const confirmVal = confirmIdInput.value.trim();
    if (confirmVal !== selectedContainer) {
      writeStatus.className = "err";
      writeStatus.textContent = "请先准确输入容器短 ID：" + selectedContainer;
      return;
    }
    const request = selection;
    const otp = code.value.trim();
    code.value = confirmIdInput.value = "";
    startBtn.disabled = stopBtn.disabled = restartBtn.disabled = true;
    writeStatus.className = "muted";
    writeStatus.textContent = "正在签发 Ed25519 票据并执行 " + action + "...";
    try {
      const resp = await fetch(
        "/api/admin/client/" + encodeURIComponent(uuid) + "/docker/containers/" + encodeURIComponent(selectedContainer) + "/" + action,
        {
          method: "POST",
          credentials: "same-origin",
          redirect: "error",
          headers: { "Content-Type": "application/json", "X-2FA-Code": otp },
          body: JSON.stringify({ confirm: confirmVal, timeout: 10, reason: writeReasonInput.value.trim() }),
        }
      );
      const body = await resp.json().catch(() => ({}));
      if (request !== selection) return;
      if (!resp.ok || body.status === "error") {
        throw new Error(body.message || "HTTP " + resp.status);
      }
      const data = body.data;
      if (body.status !== "success" || data?.id !== confirmVal || data.action !== action ||
          !["ok", "not_modified"].includes(data.status)) {
        throw new Error("未收到匹配的操作回执，请核对容器状态");
      }
      const previous = listing;
      await loadDocker();
      if (listing === previous + 1 && !infoCard.hidden && !selectedContainer) {
        setStatus("容器 " + confirmVal + " · " + action + " · " + data.status, false);
      }
    } catch (err) {
      if (request !== selection) return;
      writeStatus.className = "err";
      writeStatus.textContent = "操作未确认：" + err.message;
    } finally {
      if (request === selection) startBtn.disabled = stopBtn.disabled = restartBtn.disabled = false;
    }
  }

  async function loadContainerDetail() {
    const uuid = nodeSelect.value;
    if (!uuid || !selectedContainer) return;
    const current = ++detail;
    const tail = Math.max(1, Math.min(500, parseInt(tailInput.value, 10) || 100));
    inspectPre.textContent = "加载中...";
    statsPre.textContent = "加载中...";
    logsPre.textContent = "加载中...";
    const base = "/api/admin/client/" + encodeURIComponent(uuid) + "/docker/containers/" + encodeURIComponent(selectedContainer);
    const [ins, st, lg] = await Promise.allSettled([
      apiGet(base),
      apiGet(base + "/stats"),
      apiGet(base + "/logs?tail=" + tail + "&timestamps=true"),
    ]);
    if (current !== detail) return;
    inspectPre.textContent = ins.status === "fulfilled" ? JSON.stringify(ins.value, null, 2) : "错误: " + ins.reason.message;
    statsPre.textContent = st.status === "fulfilled" ? JSON.stringify(st.value, null, 2) : "错误: " + st.reason.message;
    if (lg.status === "fulfilled") {
      logsHeading.textContent = "有限日志（tail=" + lg.value.tail + "，字节=" + lg.value.bytes + (lg.value.truncated ? "，已按 64 KiB 截断" : "") + "）";
      logsPre.textContent = lg.value.output || "(无输出)";
    } else {
      logsHeading.textContent = "有限日志";
      logsPre.textContent = "错误: " + lg.reason.message;
    }
  }

  nodeSelect.addEventListener("change", loadDocker);
  showAll.addEventListener("change", loadDocker);
  refreshBtn.addEventListener("click", loadDocker);
  reloadDetailBtn.addEventListener("click", loadContainerDetail);
  startBtn.addEventListener("click", () => runLifecycleAction("start"));
  restartBtn.addEventListener("click", () => runLifecycleAction("restart"));
  stopBtn.addEventListener("click", () => runLifecycleAction("stop"));
  loadNodes();
})();
