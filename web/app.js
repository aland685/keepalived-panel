const state = {
  overview: null,
  pollTimer: null,
  peerDialogMode: 'export',
};

const $ = (id) => document.getElementById(id);

async function api(path, options = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    ...options,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data;
}

function toast(msg, isErr = false) {
  const el = $('toast');
  el.textContent = msg;
  el.style.borderColor = isErr ? '#ef4444' : '#10b981';
  el.classList.remove('hidden');
  setTimeout(() => el.classList.add('hidden'), 3200);
}

function stateBadge(st) {
  const map = {
    MASTER: ['pill-green', '● MASTER (正在承载)'],
    BACKUP: ['pill-sky', '○ BACKUP (热备待命)'],
    MAINTENANCE: ['pill-amber', '⏸ MAINTENANCE (维护让出)'],
    FAULT: ['pill-red', '✕ FAULT (健康检查异常)'],
    DISABLED: ['pill-muted', '已禁用'],
  };
  const [cls, label] = map[st] || ['pill-muted', st || '未知'];
  return `<span class="pill ${cls}">${label}</span>`;
}

async function boot() {
  try {
    const me = await api('/api/auth/me');
    if (me.authenticated) {
      showApp();
    } else {
      showLogin();
    }
  } catch {
    showLogin();
  }
}

function showLogin() {
  if (state.pollTimer) clearInterval(state.pollTimer);
  $('appView').classList.add('hidden');
  $('loginView').classList.remove('hidden');
}

function showApp() {
  $('loginView').classList.add('hidden');
  $('appView').classList.remove('hidden');
  refreshOverview();
  if (state.pollTimer) clearInterval(state.pollTimer);
  state.pollTimer = setInterval(refreshOverview, 3000);
}

async function refreshOverview() {
  try {
    const data = await api('/api/overview');
    state.overview = data;
    renderOverview(data);
  } catch (err) {
    if (err.message.includes('unauthorized')) {
      showLogin();
    }
  }
}

function renderOverview(data) {
  $('nodeNameTitle').textContent = data.node_name || 'NAS 节点';
  if (data.version) {
    $('versionBadge').textContent = 'v' + String(data.version).replace(/^v/, '');
  }
  const daemonBadge = $('daemonBadge');
  if (data.keepalived_running) {
    daemonBadge.className = 'pill pill-green';
    daemonBadge.textContent = 'Keepalived 运行中';
  } else {
    daemonBadge.className = 'pill pill-muted';
    daemonBadge.textContent = data.instances.some((i) => i.enabled) ? 'Keepalived 未运行' : '待机（无启用业务）';
  }

  const peerBadge = $('peerBadge');
  const peerStrip = $('peerStrip');
  if (data.peer_panel_url && data.peer_summary) {
    peerBadge.classList.remove('hidden');
    peerStrip.classList.remove('hidden');
    if (data.peer_summary.reachable) {
      peerBadge.className = 'pill pill-green';
      peerBadge.textContent = `对端在线: ${data.peer_summary.node_name}`;
      const pills = (data.peer_summary.instances || [])
        .map((pi) => `<span class="meta-tag">${esc(pi.name)}: <strong>${esc(pi.status?.state || 'UNKNOWN')}</strong></span>`)
        .join('');
      $('peerStripBody').innerHTML = `<strong>${esc(data.peer_summary.node_name)}</strong> (${esc(data.peer_panel_url)}) ${pills || '<span class="muted">暂无业务</span>'}`;
    } else {
      peerBadge.className = 'pill pill-red';
      peerBadge.textContent = '对端离线/不可达';
      $('peerStripBody').innerHTML = `<span class="error-text" style="margin:0">无法连接对端 ${esc(data.peer_panel_url)}：${esc(data.peer_summary.error || '超时')}</span>`;
    }
  } else {
    peerBadge.classList.add('hidden');
    peerStrip.classList.add('hidden');
  }

  const sb = $('splitBrainBanner');
  if (data.split_brain_alerts && data.split_brain_alerts.length > 0) {
    sb.textContent = data.split_brain_alerts.map((a) => `[${a.instance_name}] ${a.message}`).join(' | ');
    sb.classList.remove('hidden');
  } else {
    sb.classList.add('hidden');
  }

  const errBanner = $('daemonErrorBanner');
  if (data.last_error) {
    errBanner.textContent = 'Keepalived 异常：' + data.last_error;
    errBanner.classList.remove('hidden');
  } else {
    errBanner.classList.add('hidden');
  }

  const grid = $('instancesGrid');
  const empty = $('emptyState');
  if (!data.instances || data.instances.length === 0) {
    grid.innerHTML = '';
    empty.classList.remove('hidden');
    return;
  }
  empty.classList.add('hidden');

  grid.innerHTML = data.instances.map((inst) => {
    const st = inst.status || {};
    const probes = (st.check_results || []).map((cr) => `
      <div class="probe-item">
        <span><span class="dot ${cr.healthy ? 'dot-ok' : 'dot-fail'}"></span>${esc(cr.type.toUpperCase())} ${esc(cr.target)}</span>
        <span class="muted">${cr.healthy ? `${cr.latency_ms}ms` : esc(cr.error || '异常')}</span>
      </div>
    `).join('');

    const maintBtn = inst.maintenance
      ? `<button class="btn btn-sm btn-primary" onclick="toggleMaint('${inst.id}', false)">恢复热备</button>`
      : `<button class="btn btn-sm btn-warn" onclick="toggleMaint('${inst.id}', true)">切到备机（维护）</button>`;

    const syncBtn = data.peer_panel_url
      ? `<button class="btn btn-sm btn-secondary" onclick="syncToPeer('${inst.id}')">一键同步到对端</button>`
      : `<button class="btn btn-sm btn-secondary" onclick="exportPeer('${inst.id}')">生成对端配置</button>`;

    return `
      <article class="card">
        <div class="card-head">
          <div>
            <h3 class="card-title">${esc(inst.name)}</h3>
            <div class="vip-line">VIP: ${esc((inst.vips || []).join(', '))}</div>
          </div>
          ${stateBadge(st.state)}
        </div>
        <div class="meta-row">
          <span class="meta-tag">本机 ${esc(inst.local_ip)} ↔ 对端 ${esc((inst.peer_ips || []).join(','))}</span>
          <span class="meta-tag">网卡 ${esc(inst.interface)}</span>
          <span class="meta-tag">VRID ${inst.virtual_router_id} · 权重 ${inst.priority}</span>
          ${inst.nopreempt ? '<span class="meta-tag">非抢占</span>' : ''}
          ${(inst.udp_snat_ports || []).length ? `<span class="meta-tag">UDP SNAT: ${esc(inst.udp_snat_ports.join(','))}</span>` : ''}
        </div>
        ${probes ? `<div class="probe-list">${probes}</div>` : '<div class="muted">未配置健康检查项（仅检测主机宕机）</div>'}
        <div class="card-actions">
          ${maintBtn}
          ${syncBtn}
          <button class="btn btn-sm btn-secondary" onclick="openEditInstance('${inst.id}')">编辑</button>
          <button class="btn btn-sm btn-danger" onclick="deleteInstance('${inst.id}', '${esc(inst.name)}')">删除</button>
        </div>
      </article>
    `;
  }).join('');
}

function populateInterfaces(selectedName) {
  const sel = $('instInterface');
  const ifaces = state.overview?.interfaces || [];
  const def = state.overview?.default_interface || '';
  if (ifaces.length === 0) {
    sel.innerHTML = `<option value="${esc(selectedName || 'eth0')}">${esc(selectedName || 'eth0')}</option>`;
    return;
  }
  sel.innerHTML = ifaces.map((ifc) => {
    const label = `${ifc.name} (${(ifc.ipv4_addrs || []).join(', ')})${ifc.is_default ? ' [默认]' : ''}`;
    return `<option value="${esc(ifc.name)}">${esc(label)}</option>`;
  }).join('');
  sel.value = selectedName || def || ifaces[0].name;
}

function fillLocalIPFromInterface() {
  const ifname = $('instInterface').value;
  const ifaces = state.overview?.interfaces || [];
  const found = ifaces.find((i) => i.name === ifname);
  if (found && found.ipv4_addrs && found.ipv4_addrs.length > 0 && !$('instLocalIP').value.trim()) {
    $('instLocalIP').value = found.ipv4_addrs[0];
  }
}

function addCheckRow(type = 'tcp', target = '', interval = 3) {
  const row = document.createElement('div');
  row.className = 'check-row';
  row.innerHTML = `
    <select class="chk-type">
      <option value="tcp" ${type === 'tcp' ? 'selected' : ''}>TCP 端口</option>
      <option value="http" ${type === 'http' ? 'selected' : ''}>HTTP/HTTPS</option>
    </select>
    <input class="chk-target" value="${esc(target)}" placeholder="端口如 21116 或 http://127.0.0.1:8080" required />
    <input class="chk-interval" type="number" min="1" max="60" value="${interval || 3}" title="检查间隔(秒)" />
    <button type="button" class="btn btn-sm btn-danger" onclick="this.parentElement.remove()">✕</button>
  `;
  $('checksList').appendChild(row);
}

function openNewInstance(templateName = '') {
  $('instanceModalTitle').textContent = '新增高可用业务';
  $('instId').value = '';
  $('instName').value = '';
  $('instRole').value = 'primary';
  $('instPriority').value = 120;
  $('instNoPreempt').checked = true;
  $('instEnabled').checked = true;
  $('instVIP').value = '';
  $('instLocalIP').value = '';
  $('instPeerIPs').value = '';
  $('instVRID').value = nextAvailableVRID();
  $('instAuthPass').value = 'RdHa2026';
  $('instUDPSNATPorts').value = '';
  $('checksList').innerHTML = '';

  populateInterfaces('');
  fillLocalIPFromInterface();

  if (templateName) applyTemplate(templateName);
  $('instanceDialog').showModal();
}

function nextAvailableVRID() {
  const used = new Set((state.overview?.instances || []).map((i) => i.virtual_router_id));
  for (let v = 51; v <= 250; v++) {
    if (!used.has(v)) return v;
  }
  return 51;
}

function applyTemplate(name) {
  $('checksList').innerHTML = '';
  if (name === 'rustdesk') {
    $('instName').value = 'RustDesk 中转';
    if (!$('instVIP').value) $('instVIP').value = '192.168.0.35/24';
    addCheckRow('tcp', '21116', 3);
    addCheckRow('tcp', '21117', 3);
    $('instUDPSNATPorts').value = '21116';
  } else if (name === 'nginx') {
    $('instName').value = '反向代理 (NPM/Nginx)';
    addCheckRow('tcp', '80', 3);
    addCheckRow('tcp', '443', 3);
  } else if (name === 'web') {
    $('instName').value = 'Web 服务';
    addCheckRow('http', 'http://127.0.0.1:8080/', 3);
  }
}

window.openEditInstance = function (id) {
  const inst = (state.overview?.instances || []).find((i) => i.id === id);
  if (!inst) return;
  $('instanceModalTitle').textContent = '编辑业务：' + inst.name;
  $('instId').value = inst.id;
  $('instName').value = inst.name;
  $('instRole').value = inst.role || 'primary';
  $('instPriority').value = inst.priority;
  $('instNoPreempt').checked = !!inst.nopreempt;
  $('instEnabled').checked = !!inst.enabled;
  $('instVIP').value = (inst.vips || []).join(', ');
  $('instLocalIP').value = inst.local_ip;
  $('instPeerIPs').value = (inst.peer_ips || []).join(', ');
  $('instVRID').value = inst.virtual_router_id;
  $('instAuthPass').value = inst.auth_pass;
  $('instUDPSNATPorts').value = (inst.udp_snat_ports || []).join(', ');
  populateInterfaces(inst.interface);

  $('checksList').innerHTML = '';
  (inst.checks || []).forEach((c) => addCheckRow(c.type, c.target, c.interval));
  $('instanceDialog').showModal();
};

window.deleteInstance = async function (id, name) {
  if (!confirm(`确定删除业务「${name}」吗？`)) return;
  try {
    await api(`/api/instances/${id}`, { method: 'DELETE' });
    toast('已删除并重载 Keepalived');
    refreshOverview();
  } catch (err) {
    toast(err.message, true);
  }
};

window.toggleMaint = async function (id, maintenance) {
  try {
    await api(`/api/instances/${id}/maintenance`, {
      method: 'POST',
      body: JSON.stringify({ maintenance }),
    });
    toast(maintenance ? '已进入维护模式，3~6 秒内切给备机' : '已退出维护模式');
    refreshOverview();
  } catch (err) {
    toast(err.message, true);
  }
};

window.exportPeer = async function (id) {
  try {
    const peerObj = await api(`/api/instances/${id}/peer-export`, { method: 'POST' });
    state.peerDialogMode = 'export';
    $('peerJsonTitle').textContent = '对端节点导入配置';
    $('peerJsonHint').textContent = '已自动互换本机/对端 IP 并调整优先级。复制下方内容，到另一台 NAS 面板点击「导入配置」粘贴即可：';
    $('peerJsonText').value = JSON.stringify(peerObj, null, 2);
    $('btnPeerJsonAction').textContent = '复制配置';
    $('peerJsonDialog').showModal();
  } catch (err) {
    toast(err.message, true);
  }
};

window.syncToPeer = async function (id) {
  try {
    await api(`/api/instances/${id}/sync-peer`, { method: 'POST' });
    toast('已成功推送到对端节点并生效！');
    refreshOverview();
  } catch (err) {
    toast(err.message, true);
  }
};

function esc(s) {
  return String(s ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;');
}

// Event bindings
$('loginForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  $('loginError').classList.add('hidden');
  try {
    await api('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ password: $('loginPassword').value }),
    });
    $('loginPassword').value = '';
    showApp();
  } catch (err) {
    $('loginError').textContent = err.message;
    $('loginError').classList.remove('hidden');
  }
});

$('btnLogout').addEventListener('click', async () => {
  await api('/api/auth/logout', { method: 'POST' }).catch(() => {});
  showLogin();
});

$('btnAddInstance').addEventListener('click', () => openNewInstance(''));
$('btnEmptyAdd').addEventListener('click', () => openNewInstance('rustdesk'));
$('btnAddCheck').addEventListener('click', () => addCheckRow('tcp', '', 3));
$('instInterface').addEventListener('change', fillLocalIPFromInterface);
$('instRole').addEventListener('change', (e) => {
  $('instPriority').value = e.target.value === 'primary' ? 120 : 100;
});

document.querySelectorAll('[data-tpl]').forEach((btn) => {
  btn.addEventListener('click', () => applyTemplate(btn.dataset.tpl));
});

document.querySelectorAll('[data-close]').forEach((btn) => {
  btn.addEventListener('click', () => $(btn.dataset.close).close());
});

$('instanceForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const checks = Array.from($('checksList').querySelectorAll('.check-row')).map((row) => ({
    type: row.querySelector('.chk-type').value,
    target: row.querySelector('.chk-target').value.trim(),
    interval: Number(row.querySelector('.chk-interval').value) || 3,
  }));

  const payload = {
    id: $('instId').value,
    name: $('instName').value.trim(),
    role: $('instRole').value,
    interface: $('instInterface').value,
    virtual_router_id: Number($('instVRID').value),
    priority: Number($('instPriority').value),
    nopreempt: $('instNoPreempt').checked,
    enabled: $('instEnabled').checked,
    local_ip: $('instLocalIP').value.trim(),
    peer_ips: $('instPeerIPs').value.split(',').map((s) => s.trim()).filter(Boolean),
    vips: $('instVIP').value.split(',').map((s) => s.trim()).filter(Boolean),
    auth_pass: $('instAuthPass').value.trim(),
    advert_int: 1,
    udp_snat_ports: $('instUDPSNATPorts').value.split(',').map((s) => parseInt(s.trim(), 10)).filter((n) => Number.isInteger(n) && n > 0),
    checks,
  };

  try {
    await api('/api/instances', { method: 'POST', body: JSON.stringify(payload) });
    $('instanceDialog').close();
    toast('保存成功，Keepalived 已热加载');
    refreshOverview();
  } catch (err) {
    toast(err.message, true);
  }
});

$('btnSettings').addEventListener('click', () => {
  const d = state.overview;
  if (!d) return;
  $('setNodeName').value = d.node_name || '';
  $('setPeerURL').value = d.peer_panel_url || '';
  $('setPeerPass').value = '';
  const n = d.notification || {};
  $('setQmsgKey').value = n.qmsg_key || '';
  $('setQmsgMode').value = n.qmsg_mode || 'send';
  $('setQmsgQQ').value = n.qmsg_qq || '';
  $('setWebhook').value = n.webhook_url || '';
  $('setOnMaster').checked = n.notify_on_master !== false;
  $('setOnBackup').checked = n.notify_on_backup !== false;
  $('setOnFault').checked = n.notify_on_fault !== false;
  $('settingsDialog').showModal();
});

function collectNotifyForm() {
  return {
    qmsg_key: $('setQmsgKey').value.trim(),
    qmsg_mode: $('setQmsgMode').value,
    qmsg_qq: $('setQmsgQQ').value.trim(),
    webhook_url: $('setWebhook').value.trim(),
    notify_on_master: $('setOnMaster').checked,
    notify_on_backup: $('setOnBackup').checked,
    notify_on_fault: $('setOnFault').checked,
  };
}

$('btnTestNotify').addEventListener('click', async () => {
  try {
    await api('/api/notify/test', {
      method: 'POST',
      body: JSON.stringify({ notification: collectNotifyForm() }),
    });
    toast('测试推送已发送！请检查 QQ / 群消息');
  } catch (err) {
    toast('发送失败：' + err.message, true);
  }
});

$('settingsForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const peerPass = $('setPeerPass').value;
  try {
    await api('/api/settings', {
      method: 'POST',
      body: JSON.stringify({
        node_name: $('setNodeName').value.trim(),
        peer_panel_url: $('setPeerURL').value.trim(),
        peer_panel_password: peerPass === '' ? '__KEEP__' : peerPass,
        notification: collectNotifyForm(),
      }),
    });
    $('settingsDialog').close();
    toast('系统与通知设置已保存');
    refreshOverview();
  } catch (err) {
    toast(err.message, true);
  }
});

$('btnImport').addEventListener('click', () => {
  state.peerDialogMode = 'import';
  $('peerJsonTitle').textContent = '导入对端配置';
  $('peerJsonHint').textContent = '请粘贴从另一台 NAS 面板「生成对端配置」复制的 JSON 内容（若需指定网卡可保存后再编辑）：';
  $('peerJsonText').value = '';
  $('btnPeerJsonAction').textContent = '导入并生效';
  $('peerJsonDialog').showModal();
});

$('btnPeerJsonAction').addEventListener('click', async () => {
  if (state.peerDialogMode === 'export') {
    await navigator.clipboard.writeText($('peerJsonText').value);
    toast('已复制到剪贴板');
    return;
  }
  try {
    const parsed = JSON.parse($('peerJsonText').value);
    await api('/api/instances/import', { method: 'POST', body: JSON.stringify(parsed) });
    $('peerJsonDialog').close();
    toast('导入成功并已生效');
    refreshOverview();
  } catch (err) {
    toast('导入失败：' + err.message, true);
  }
});

async function loadLogs() {
  const data = await api('/api/logs');
  $('logsPre').textContent = (data.logs || []).join('\n') || '暂无日志';
  $('confPre').textContent = data.rendered_config || '# 暂无生效配置';
}

$('btnLogs').addEventListener('click', async () => {
  await loadLogs().catch((e) => toast(e.message, true));
  $('logsDialog').showModal();
});
$('btnRefreshLogs').addEventListener('click', () => loadLogs().catch((e) => toast(e.message, true)));

document.querySelectorAll('.tab').forEach((tab) => {
  tab.addEventListener('click', () => {
    document.querySelectorAll('.tab').forEach((t) => t.classList.remove('active'));
    tab.classList.add('active');
    const isLogs = tab.dataset.tab === 'logs';
    $('logsPre').classList.toggle('hidden', !isLogs);
    $('confPre').classList.toggle('hidden', isLogs);
  });
});

boot();
