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
  let selfInfo = null;

  function canWriteDocker(uuid) {
    if (!selfInfo) return false;
    const role = (selfInfo.user && selfInfo.user.access_role) || selfInfo.role;
    if (role === "owner") return true;
    const grants = Array.isArray(selfInfo.grants) ? selfInfo.grants : [];
    return grants.some(g => g.client_uuid === uuid && g.action === "docker.write");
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
      const [me, nodes] = await Promise.all([
        apiGet("/api/admin/access/self").catch(() => null),
        apiGet("/api/admin/client/list"),
      ]);
      selfInfo = me;
      clearChildren(nodeSelect);
      const list = Array.isArray(nodes) ? nodes : [];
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
      await loadDocker();
    } catch (err) {
      setStatus("加载节点失败：" + err.message, true);
    }
  }

  async function loadDocker() {
    const uuid = nodeSelect.value;
    if (!uuid) return;
    selectedContainer = "";
    detailCard.hidden = true;
    infoCard.hidden = true;
    listCard.hidden = true;
    setStatus("正在通过 Agent 读取节点 Docker 只读信息...", false);
    try {
      const [info, containers] = await Promise.all([
        apiGet("/api/admin/client/" + encodeURIComponent(uuid) + "/docker/info"),
        apiGet("/api/admin/client/" + encodeURIComponent(uuid) + "/docker/containers?all=" + (showAll.checked ? "true" : "false")),
      ]);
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
          tr.addEventListener("click", () => selectContainer(tr, c.short_id || c.id, name));
          containerRows.appendChild(tr);
        }
      }
      listCard.hidden = false;
      setStatus("", false);
    } catch (err) {
      setStatus("读取失败：" + err.message, true);
    }
  }

  async function selectContainer(rowEl, id, name) {
    for (const r of containerRows.querySelectorAll("tr.selected")) r.classList.remove("selected");
    if (rowEl) rowEl.classList.add("selected");
    selectedContainer = id;
    detailTitle.textContent = "容器详情 · " + name + " (" + id + ")";
    const writable = canWriteDocker(nodeSelect.value);
    writeBox.hidden = !writable;
    modeBadge.textContent = writable ? "只读 + 受控启停（docker.write · 二次确认）" : "仅只读（docker.read · Ed25519 票据）";
    confirmIdInput.value = "";
 document.getElementById("sensitiveCode").value="";
    writeStatus.textContent = "";
    detailCard.hidden = false;
    await loadContainerDetail();
  }

  async function runLifecycleAction(action) {
    const uuid = nodeSelect.value;
    if (!uuid || !selectedContainer) return;
    const confirmVal = confirmIdInput.value.trim();
    if (confirmVal !== selectedContainer) {
      writeStatus.className = "err";
      writeStatus.textContent = "请先准确输入容器短 ID：" + selectedContainer;
      return;
    }
    writeStatus.className = "muted";
    writeStatus.textContent = "正在签发 Ed25519 票据并执行 " + action + "...";
    try {
      const resp = await fetch(
        "/api/admin/client/" + encodeURIComponent(uuid) + "/docker/containers/" + encodeURIComponent(selectedContainer) + "/" + action,
        {
          method: "POST",
          credentials: "same-origin",
          redirect: "error",
          headers: { "Content-Type": "application/json", "X-2FA-Code": document.getElementById("sensitiveCode").value.trim() },
          body: JSON.stringify({ confirm: confirmVal, timeout: 10, reason: writeReasonInput.value.trim() }),
        }
      );
      const body = await resp.json().catch(() => ({}));
      if (!resp.ok || body.status === "error") {
        throw new Error(body.message || "HTTP " + resp.status);
      }
      const data = body.status === "success" ? body.data : body;
      writeStatus.className = "muted";
      writeStatus.textContent = "执行完成：" + action + " (" + (data.status || "ok") + ")";
      confirmIdInput.value = "";
 document.getElementById("sensitiveCode").value="";
      await loadDocker();
    } catch (err) {
      writeStatus.className = "err";
      writeStatus.textContent = "失败：" + err.message;
    }
  }

  async function loadContainerDetail() {
    const uuid = nodeSelect.value;
    if (!uuid || !selectedContainer) return;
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
