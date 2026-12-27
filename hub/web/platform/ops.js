(function () {
  const statusBox = document.getElementById("statusBox");
  const roleBadge = document.getElementById("roleBadge");
  const navAccess = document.getElementById("navAccess");
  const navAudit = document.getElementById("navAudit");
  const nodeCard = document.getElementById("nodeCard");
  const nodeSelect = document.getElementById("nodeSelect");
  const nodeMeta = document.getElementById("nodeMeta");
  const grantBadges = document.getElementById("grantBadges");
  const fileCard = document.getElementById("fileCard");
  const filePathInput = document.getElementById("filePathInput");
  const fileRows = document.getElementById("fileRows");
  const filePreviewBox = document.getElementById("filePreviewBox");
  const filePreviewTitle = document.getElementById("filePreviewTitle");
  const filePreviewPre = document.getElementById("filePreviewPre");
  const fileWriteBox = document.getElementById("fileWriteBox");
  const fileWriteStatus = document.getElementById("fileWriteStatus");
  const mkdirNameInput = document.getElementById("mkdirNameInput");
  const delPathInput = document.getElementById("delPathInput");
  const delConfirmInput = document.getElementById("delConfirmInput");
  const execCard = document.getElementById("execCard");
  const cmdInput = document.getElementById("cmdInput");
  const cmdOutput = document.getElementById("cmdOutput");

  let selfInfo = null;
  let nodes = [];
  let selection = 0, listing = 0, preview = 0, reload = 0;
  const code = document.getElementById("sensitiveCode");
  const runBtn = document.getElementById("runCmdBtn");
  const mkdirBtn = document.getElementById("mkdirBtn");
  const delBtn = document.getElementById("delBtn");

  function writeHeaders() {
    const otp = code.value.trim();
    code.value = "";
    return { "Content-Type": "application/json", "X-2FA-Code": otp };
  }

  function resetSelection() {
    selection++;
    listing++;
    preview++;
    code.value = cmdInput.value = mkdirNameInput.value = "";
    delPathInput.value = delConfirmInput.value = "";
    filePreviewPre.textContent = filePreviewTitle.textContent = "";
    fileWriteStatus.textContent = cmdOutput.textContent = "";
    filePreviewBox.hidden = fileCard.hidden = execCard.hidden = fileWriteBox.hidden = true;
    runBtn.disabled = mkdirBtn.disabled = delBtn.disabled = false;
    clearEl(fileRows);
    clearEl(nodeMeta);
    clearEl(grantBadges);
  }

  function setStatus(msg, isErr) {
    statusBox.textContent = msg;
    statusBox.className = "card " + (isErr ? "err" : "muted");
    statusBox.hidden = !msg;
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild);
  }

  async function apiFetch(url, opts) {
    const resp = await fetch(url, Object.assign({ credentials: "same-origin", redirect: "error" }, opts || {}));
    const body = await resp.json().catch(() => ({}));
    if (!resp.ok || body.status === "error") throw new Error(body.message || "HTTP " + resp.status);
    return body.status === "success" ? body.data : body;
  }

  async function rpcCall(method, params) {
    const resp = await fetch("/api/rpc2", {
      method: "POST",
      credentials: "same-origin",
      redirect: "error",
      headers: method === "admin:fileList" ? { "Content-Type": "application/json" } : writeHeaders(),
      body: JSON.stringify({ jsonrpc: "2.0", id: String(Date.now()), method, params }),
    });
    const body = await resp.json().catch(() => ({}));
    if (!resp.ok || body.error) throw new Error((body.error && body.error.message) || "HTTP " + resp.status);
    if (!Object.hasOwn(body, "result")) throw new Error("未收到操作结果，请先核对目标状态");
    return body.result;
  }

  function currentRole() {
    if (!selfInfo) return "unknown";
    if (selfInfo.user && selfInfo.user.access_role) return selfInfo.user.access_role;
    if (selfInfo.role) return selfInfo.role;
    return "unknown";
  }

  function grantsForNode(uuid) {
    if (!selfInfo) return new Set();
    if (currentRole() === "owner") {
      return new Set(["node.read", "docker.read", "docker.write", "file.read", "file.write", "command.exec", "command.read", "terminal.open"]);
    }
    const set = new Set();
    const list = Array.isArray(selfInfo.grants) ? selfInfo.grants : [];
    for (const g of list) {
      if (g.client_uuid === uuid) set.add(g.action);
    }
    return set;
  }

  function addStat(k, v) {
    const d = document.createElement("div");
    d.className = "stat";
    const ke = document.createElement("div");
    ke.className = "k";
    ke.textContent = k;
    const ve = document.createElement("div");
    ve.className = "v";
    ve.textContent = String(v || "-");
    d.appendChild(ke);
    d.appendChild(ve);
    nodeMeta.appendChild(d);
  }

  function formatGiB(bytes) {
    if (!bytes) return "-";
    return (bytes / (1024 * 1024 * 1024)).toFixed(2) + " GiB";
  }

  function renderSelectedNode() {
    resetSelection();
    setStatus("", false);
    const uuid = nodeSelect.value;
    const node = nodes.find(n => n.uuid === uuid);
    if (!node) return;
    const granted = grantsForNode(uuid);

    for (const action of granted) {
      const b = document.createElement("span");
      b.className = "badge ok";
      b.textContent = action;
      grantBadges.appendChild(b);
    }

    addStat("节点名称", node.name || node.uuid);
    addStat("操作系统", node.os || "-");
    addStat("CPU / 架构", (node.cpu_name || "-") + " (" + (node.cpu_cores || 0) + "c / " + (node.arch || "-") + ")");
    addStat("内存 / 磁盘", formatGiB(node.mem_total) + " / " + formatGiB(node.disk_total));
    addStat("Agent 版本", node.version || "-");

    fileCard.hidden = !granted.has("file.read");
    fileWriteBox.hidden = !granted.has("file.write");
    execCard.hidden = !granted.has("command.exec");
    cmdOutput.textContent = "等待执行...";
    if (granted.has("file.read")) {
      filePathInput.value = "/";
      loadFiles();
    }
  }

  async function loadFiles() {
    const uuid = nodeSelect.value;
    if (!uuid) return;
    const request = ++listing;
    delPathInput.value = delConfirmInput.value = "";
    fileWriteStatus.textContent = "";
    preview++;
    clearEl(fileRows);
    setStatus("", false);
    filePreviewBox.hidden = true;
    try {
      const path = filePathInput.value.trim() || "/";
      const res = await rpcCall("admin:fileList", { uuid, path });
      if (request !== listing) return;
      const entries = Array.isArray(res) ? res : res?.entries;
      if (!Array.isArray(entries)) throw new Error("目录响应格式无效");
      clearEl(fileRows);
      if (entries.length === 0) {
        const tr = document.createElement("tr");
        const td = document.createElement("td");
        td.colSpan = 4;
        td.className = "muted";
        td.textContent = "目录为空。";
        tr.appendChild(td);
        fileRows.appendChild(tr);
        return;
      }
      for (const e of entries) {
        const tr = document.createElement("tr");
        tr.className = "selectable";
        const isDir = !!(e.is_dir || e.type === "dir" || e.type === "directory");
        const fullPath = e.path || (path === "/" ? "/" + e.name : path.replace(/\/$/, "") + "/" + e.name);
        [e.name || fullPath, isDir ? "dir" : (e.type || "file"), String(e.size || 0), fullPath].forEach(val => {
          const td = document.createElement("td");
          td.textContent = val;
          tr.appendChild(td);
        });
        tr.addEventListener("click", () => {
          if (request !== listing) return;
          if (isDir) {
            filePathInput.value = fullPath;
            loadFiles();
          } else {
            previewFile(fullPath);
          }
          if (!fileWriteBox.hidden && path !== "/") {
            delPathInput.value = fullPath;
            delConfirmInput.value = "";
          }
        });
        fileRows.appendChild(tr);
      }
    } catch (err) {
      if (request !== listing) return;
      setStatus("目录读取失败：" + err.message, true);
    }
  }

  async function previewFile(path) {
    const request = ++preview;
    const uuid = nodeSelect.value;
    filePreviewTitle.textContent = "文件内容 · " + path;
    filePreviewPre.textContent = "读取中...";
    filePreviewBox.hidden = false;
    try {
      const resp = await fetch("/api/admin/client/" + encodeURIComponent(uuid) + "/file/download?path=" + encodeURIComponent(path), { credentials: "same-origin" });
      const text = await resp.text();
      if (request !== preview) return;
      if (!resp.ok) throw new Error(text || "HTTP " + resp.status);
      filePreviewPre.textContent = text.slice(0, 65536);
    } catch (err) {
      if (request !== preview) return;
      filePreviewPre.textContent = "读取失败：" + err.message;
    }
  }

  async function runCommand() {
    const uuid = nodeSelect.value;
    const command = cmdInput.value.trim();
    if (!uuid || !command || runBtn.disabled) return;
    const active = selection;
    runBtn.disabled = true;
    cmdOutput.textContent = "正在签发 Ed25519 票据并下发命令...";
    try {
      const created = await apiFetch("/api/admin/task/exec", {
        method: "POST",
        headers: writeHeaders(),
        body: JSON.stringify({ command, clients: [uuid] }),
      });
      if (active !== selection) return;
      const taskId = created && (created.task_id || created.id);
      if (!taskId) throw new Error("未返回 task_id");
      if (!grantsForNode(uuid).has("command.read")) {
        cmdOutput.textContent = "任务已提交，无结果读取权限。任务 " + taskId;
        return;
      }
      for (let i = 0; i < 20; i++) {
        await new Promise(r => setTimeout(r, 800));
        if (active !== selection) return;
        try {
          const res = await apiFetch("/api/admin/task/" + encodeURIComponent(taskId) + "/result/" + encodeURIComponent(uuid));
          if (active !== selection) return;
          if (res && res.finished_at) {
            cmdOutput.textContent = "[Exit Code: " + res.exit_code + "]\n" + (res.result || "");
            return;
          }
        } catch (err) {
          if (active !== selection) return;
          cmdOutput.textContent = "任务已提交，查询失败，请勿重复执行。任务 " + taskId + " · " + err.message;
          return;
        }
      }
      cmdOutput.textContent = "任务已提交（task_id=" + taskId + "），等待结果超时，请稍后刷新查看。";
    } catch (err) {
      if (active !== selection) return;
      cmdOutput.textContent = "未确认执行结果，请先核对任务：" + err.message;
    } finally {
      if (active === selection) runBtn.disabled = false;
    }
  }

  async function init() {
    const current = ++reload;
    resetSelection();
    selfInfo = null;
    nodes = [];
    nodeCard.hidden = navAudit.hidden = navAccess.hidden = true;
    roleBadge.textContent = "";
    clearEl(nodeSelect);
    setStatus("正在加载账户权限与节点列表...", false);
    try {
      const result = await Promise.all([
        apiFetch("/api/admin/access/self"),
        apiFetch("/api/admin/client/list"),
      ]);
      if (current !== reload) return;
      [selfInfo, nodes] = result;
      nodes = Array.isArray(nodes) ? nodes : [];
      const role = currentRole();
      const uname = (selfInfo && selfInfo.user && selfInfo.user.username) ? selfInfo.user.username + " · " : "";
      roleBadge.textContent = "账户：" + uname + role;
      if (role === "owner") {
        navAccess.hidden = false;
        navAudit.hidden = false;
      }
      clearEl(nodeSelect);
      if (nodes.length === 0) {
        setStatus("当前账户没有已授权的可见节点。", false);
        return;
      }
      for (const n of nodes) {
        const opt = document.createElement("option");
        opt.value = n.uuid;
        opt.textContent = (n.name || n.uuid) + " (" + n.uuid.slice(0, 8) + ")";
        nodeSelect.appendChild(opt);
      }
      nodeCard.hidden = false;
      setStatus("", false);
      renderSelectedNode();
    } catch (err) {
      if (current !== reload) return;
      setStatus("初始化失败：" + err.message, true);
    }
  }

  function goUpDir() {
    const cur = (filePathInput.value.trim() || "/").replace(/\/+$/, "");
    if (!cur || cur === "/") {
      filePathInput.value = "/";
      loadFiles();
      return;
    }
    const idx = cur.lastIndexOf("/");
    filePathInput.value = idx <= 0 ? "/" : cur.slice(0, idx);
    loadFiles();
  }

  async function doMkdir() {
    if (mkdirBtn.disabled || delBtn.disabled) return;
    const active = selection;
    const uuid = nodeSelect.value;
    const base = (filePathInput.value.trim() || "/").replace(/\/+$/, "");
    const name = mkdirNameInput.value.trim();
    if (!uuid || !name || name.includes("/") || name === "." || name === "..") {
      fileWriteStatus.className = "err";
      fileWriteStatus.textContent = "请输入合法的子目录名（不含 /）";
      return;
    }
    if (!base) {
      fileWriteStatus.textContent = "请先进入已授权目录";
      return;
    }
    const target = base + "/" + name;
    fileWriteStatus.className = "muted";
    fileWriteStatus.textContent = "正在创建目录 " + target + "...";
    mkdirBtn.disabled = delBtn.disabled = true;
    const dir = listing;
    try {
      await rpcCall("admin:fileMkdir", { uuid, path: target });
      if (active !== selection || dir !== listing) return;
      mkdirNameInput.value = "";
      fileWriteStatus.className = "muted";
      await loadFiles();
      if (active === selection && listing === dir + 1) fileWriteStatus.textContent = "已创建目录：" + target;
    } catch (err) {
      if (active !== selection || dir !== listing) return;
      fileWriteStatus.className = "err";
      fileWriteStatus.textContent = "创建失败：" + err.message;
    } finally {
      if (active === selection) mkdirBtn.disabled = delBtn.disabled = false;
    }
  }

  async function doDelete() {
    if (mkdirBtn.disabled || delBtn.disabled) return;
    const active = selection;
    const uuid = nodeSelect.value;
    const target = delPathInput.value;
    if (!uuid || !target || target !== target.trim() || target === "/") {
      fileWriteStatus.className = "err";
      fileWriteStatus.textContent = "请先从列表中选择要删除的文件或目录";
      return;
    }
    const baseName = target.split("/").filter(Boolean).pop() || "";
    if (delConfirmInput.value.trim() !== baseName) {
      fileWriteStatus.className = "err";
      fileWriteStatus.textContent = "请准确输入名称以确认不可撤销删除：" + baseName;
      return;
    }
    fileWriteStatus.className = "muted";
    fileWriteStatus.textContent = "正在删除 " + target + "...";
    mkdirBtn.disabled = delBtn.disabled = true;
    const dir = listing;
    try {
      await rpcCall("admin:fileDelete", { uuid, path: target });
      if (active !== selection || dir !== listing) return;
      const curDir = (filePathInput.value.trim() || "/").replace(/\/+$/, "");
      const cleanTarget = target.replace(/\/+$/, "");
      if (curDir === cleanTarget || curDir.startsWith(cleanTarget + "/")) {
        const idx = cleanTarget.lastIndexOf("/");
        filePathInput.value = idx <= 0 ? "/" : cleanTarget.slice(0, idx);
      }
      delPathInput.value = "";
      delConfirmInput.value = "";
      filePreviewBox.hidden = true;
      fileWriteStatus.className = "muted";
      await loadFiles();
      if (active === selection && listing === dir + 1) fileWriteStatus.textContent = "已删除：" + target;
    } catch (err) {
      if (active !== selection || dir !== listing) return;
      fileWriteStatus.className = "err";
      fileWriteStatus.textContent = "删除失败：" + err.message;
    } finally {
      if (active === selection) mkdirBtn.disabled = delBtn.disabled = false;
    }
  }

  nodeSelect.addEventListener("change", renderSelectedNode);
  document.getElementById("reloadBtn").addEventListener("click", init);
  document.getElementById("upDirBtn").addEventListener("click", goUpDir);
  document.getElementById("listFilesBtn").addEventListener("click", loadFiles);
  document.getElementById("mkdirBtn").addEventListener("click", doMkdir);
  document.getElementById("delBtn").addEventListener("click", doDelete);
  document.getElementById("runCmdBtn").addEventListener("click", runCommand);
  init();
})();
