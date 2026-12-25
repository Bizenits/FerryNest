// FerryNest Hub web page, part 2: account (access tokens, authorized apps,
// agent activity), the enterprise SSO button, the OAuth consent page and the
// admin access settings. Loaded before the main script; uses its helpers
// (t, api, esc, jsq, $, header, copy, toast, ago) at call time. Values that
// go into onclick handlers pass through jsq (JS string, then HTML escaped):
// token, app and user names are chosen by other people.
const L2 = {
 en: {
  '修改密码':'Change password','修改后，其它浏览器会退出登录，还没用过的连接链接和配对码也会失效。已连接的电脑不受影响。':'Other browsers are signed out, and connection links and pairing codes that were not used yet stop working. Connected computers are not affected.','现在的密码':'Current password','新密码（至少 10 位）':'New password (at least 10 characters)','密码已修改':'Password changed',
  '账号':'Account','用单位账号登录':'Sign in with your organization account','或':'or',
  '单位账号登录失败，请重试或联系管理员':'Organization sign-in failed. Try again or contact the admin.','已取消单位账号登录':'Organization sign-in was cancelled.',
  '该邮箱域名不允许登录此服务器':'This email domain may not sign in to this server.','此单位账号还没有对应的用户，请联系管理员':'This organization account has no user on this server yet. Contact the admin.',
  '访问令牌':'Access tokens','给智能体和自动化脚本使用的令牌，用来访问远程 MCP 地址 {url}。令牌只能看到账号级信息（电脑、空间、同步进度），看不到任何文件。':'Tokens for agents and scripts to use the remote MCP endpoint {url}. They see account-level information only (computers, spaces, sync progress), never files.',
  '令牌名称，例如：Claude Code':'Token name, e.g. Claude Code','只读':'Read only','可管理':'Manage','7 天':'7 days','30 天':'30 days','90 天':'90 days','永不过期':'Never expires','创建令牌':'Create token',
  '请立即复制，令牌只显示这一次':'Copy it now: the token is shown only once','在 Claude Code 中添加：':'Add it to Claude Code:',
  '还没有令牌':'No tokens yet','到期 {date}':'expires {date}','最后使用 {when}':'last used {when}','从未使用':'never used','吊销':'Revoke','确定吊销「{name}」吗？使用它的智能体会立即失去访问权限。':'Revoke "{name}"? Agents using it lose access right away.','已吊销':'Revoked',
  '已授权的应用':'Authorized apps','通过 OAuth 连接的应用，例如 Claude.ai 的自定义连接器。':'Apps connected with OAuth, such as a Claude.ai custom connector.','还没有授权任何应用':'No authorized apps yet','撤销授权':'Revoke access',
  '单位账号':'Organization account','绑定后可以用单位账号登录这个账号。':'Link it to sign in to this account with your organization account.','绑定单位账号':'Link organization account',
  '智能体操作记录':'Agent activity','智能体通过远程 MCP 执行的管理操作。':'Management actions agents performed through the remote MCP endpoint.','暂无记录':'Nothing yet','失败：{err}':'failed: {err}',
  '访问控制':'Access control','新电脑需要管理员批准':'New computers need admin approval','开启后，普通用户新连接的电脑要等管理员批准后才会开始同步。':'When on, a new computer of a regular user starts syncing only after an admin approves it.',
  '只允许用单位账号登录（关闭密码登录）':'Only organization sign-in (turn off password login)','单位账号登录（SSO）：{issuer}':'Organization sign-in (SSO): {issuer}','未配置单位账号登录（SSO）':'Organization sign-in (SSO) is not configured',
  '等待批准的电脑':'Computers waiting for approval','没有等待批准的电脑':'No computers waiting','批准':'Approve','拒绝':'Reject','已批准':'Approved','确定拒绝「{name}」吗？':'Reject "{name}"?',
  '所有访问令牌和应用':'All access tokens and apps','应用':'app','令牌':'token',
  '授权请求无效':'Invalid authorization request','授权「{app}」访问你的 FerryNest':'Allow "{app}" to access your FerryNest','授权后将跳转到 {host}。只有在你信任这个应用时才允许。':'After you allow it you go to {host}. Only allow apps you trust.',
  '它将可以查看你的电脑、空间和各电脑的同步进度。':'It can see your computers, spaces and the sync progress of each computer.','同时允许管理：把电脑加入空间、生成连接链接、邀请新用户（仅管理员）':'Also allow management: add computers to spaces, create connection links, invite users (admins only)',
  '它看不到任何文件名或文件内容，也不能删除空间或移除电脑。可以随时在「账号」中撤销授权。':'It cannot see any file names or contents, delete spaces or remove computers. You can revoke access any time under Account.',
  '当前账号：{user}':'Signed in as {user}','允许':'Allow','等待管理员批准':'waiting for admin approval'
 },
 'zh-TW': {
  '修改密码':'修改密碼','修改后，其它浏览器会退出登录，还没用过的连接链接和配对码也会失效。已连接的电脑不受影响。':'修改後，其他瀏覽器會登出，還沒用過的連線連結和配對碼也會失效。已連線的電腦不受影響。','现在的密码':'目前的密碼','新密码（至少 10 位）':'新密碼（至少 10 個字元）','密码已修改':'密碼已修改',
  '账号':'帳號','用单位账号登录':'用單位帳號登入','或':'或',
  '单位账号登录失败，请重试或联系管理员':'單位帳號登入失敗，請重試或聯絡管理員','已取消单位账号登录':'已取消單位帳號登入',
  '该邮箱域名不允许登录此服务器':'此電子郵件網域不允許登入這台伺服器','此单位账号还没有对应的用户，请联系管理员':'此單位帳號還沒有對應的使用者，請聯絡管理員',
  '访问令牌':'存取權杖','给智能体和自动化脚本使用的令牌，用来访问远程 MCP 地址 {url}。令牌只能看到账号级信息（电脑、空间、同步进度），看不到任何文件。':'給智慧代理和自動化腳本使用的權杖，用來存取遠端 MCP 位址 {url}。權杖只能看到帳號層級的資訊（電腦、空間、同步進度），看不到任何檔案。',
  '令牌名称，例如：Claude Code':'權杖名稱，例如：Claude Code','只读':'唯讀','可管理':'可管理','7 天':'7 天','30 天':'30 天','90 天':'90 天','永不过期':'永不過期','创建令牌':'建立權杖',
  '请立即复制，令牌只显示这一次':'請立即複製，權杖只顯示這一次','在 Claude Code 中添加：':'在 Claude Code 中新增：',
  '还没有令牌':'還沒有權杖','到期 {date}':'到期 {date}','最后使用 {when}':'最後使用 {when}','从未使用':'從未使用','吊销':'撤銷','确定吊销「{name}」吗？使用它的智能体会立即失去访问权限。':'確定撤銷「{name}」嗎？使用它的智慧代理會立即失去存取權限。','已吊销':'已撤銷',
  '已授权的应用':'已授權的應用程式','通过 OAuth 连接的应用，例如 Claude.ai 的自定义连接器。':'透過 OAuth 連線的應用程式，例如 Claude.ai 的自訂連接器。','还没有授权任何应用':'還沒有授權任何應用程式','撤销授权':'撤銷授權',
  '单位账号':'單位帳號','绑定后可以用单位账号登录这个账号。':'綁定後可以用單位帳號登入這個帳號。','绑定单位账号':'綁定單位帳號',
  '智能体操作记录':'智慧代理操作記錄','智能体通过远程 MCP 执行的管理操作。':'智慧代理透過遠端 MCP 執行的管理操作。','暂无记录':'尚無記錄','失败：{err}':'失敗：{err}',
  '访问控制':'存取控制','新电脑需要管理员批准':'新電腦需要管理員核准','开启后，普通用户新连接的电脑要等管理员批准后才会开始同步。':'開啟後，一般使用者新連線的電腦要等管理員核准後才會開始同步。',
  '只允许用单位账号登录（关闭密码登录）':'只允許用單位帳號登入（關閉密碼登入）','单位账号登录（SSO）：{issuer}':'單位帳號登入（SSO）：{issuer}','未配置单位账号登录（SSO）':'尚未設定單位帳號登入（SSO）',
  '等待批准的电脑':'等待核准的電腦','没有等待批准的电脑':'沒有等待核准的電腦','批准':'核准','拒绝':'拒絕','已批准':'已核准','确定拒绝「{name}」吗？':'確定拒絕「{name}」嗎？',
  '所有访问令牌和应用':'所有存取權杖和應用程式','应用':'應用程式','令牌':'權杖',
  '授权请求无效':'授權請求無效','授权「{app}」访问你的 FerryNest':'授權「{app}」存取你的 FerryNest','授权后将跳转到 {host}。只有在你信任这个应用时才允许。':'授權後將前往 {host}。只有在你信任這個應用程式時才允許。',
  '它将可以查看你的电脑、空间和各电脑的同步进度。':'它將可以查看你的電腦、空間和各電腦的同步進度。','同时允许管理：把电脑加入空间、生成连接链接、邀请新用户（仅管理员）':'同時允許管理：把電腦加入空間、產生連線連結、邀請新使用者（僅限管理員）',
  '它看不到任何文件名或文件内容，也不能删除空间或移除电脑。可以随时在「账号」中撤销授权。':'它看不到任何檔名或檔案內容，也不能刪除空間或移除電腦。可以隨時在「帳號」中撤銷授權。',
  '当前账号：{user}':'目前帳號：{user}','允许':'允許','等待管理员批准':'等待管理員核准'
 }
};
// ---- code ----
function accountTabLabel() { return t('账号'); }
const scopeLabel = s => s === 'manage' ? t('可管理') : t('只读');
const fmtDate = ts => new Date(ts).toLocaleDateString(lang);
const pendingBadge = d => d.pending ? ` <span class="small muted">${t('等待管理员批准')}</span>` : '';

// ssoErrorText explains the ?sso_error= code the SSO callback sends back.
function ssoErrorText() {
  const code = new URLSearchParams(location.search).get('sso_error');
  if (!code) return '';
  const errs = {failed: t('单位账号登录失败，请重试或联系管理员'), denied: t('已取消单位账号登录'),
    domain: t('该邮箱域名不允许登录此服务器'), nouser: t('此单位账号还没有对应的用户，请联系管理员')};
  return errs[code] || errs.failed;
}

async function ssoDecorate() {
  let m = {}; try { m = await api('GET', '/auth/methods'); } catch {}
  const f = $('#f'); if (!f) return;
  const msg = ssoErrorText();
  const box = document.createElement('div');
  if (m.sso) {
    const next = location.pathname === '/oauth/authorize' ? location.pathname + location.search : '/';
    box.innerHTML = `<a class="btn primary big block" href="/api/v1/auth/oidc/start?next=${encodeURIComponent(next)}">${esc(m.ssoButton || t('用单位账号登录'))}</a>` +
      (m.password ? `<p class="small muted" style="text-align:center;margin:14px 0 0">${t('或')}</p>` : '');
  }
  if (msg) box.innerHTML += `<div class="err">${esc(msg)}</div>`;
  f.parentNode.insertBefore(box, f);
  if (!m.password && m.sso) { // password login is off: hide the form and the sign-up link
    for (let n = f; n; n = n.nextElementSibling) n.style.display = 'none';
  }
}

async function pageAccount() {
  const [tk, au] = await Promise.all([api('GET', '/tokens'), api('GET', '/audit')]);
  let m = {}; try { m = await api('GET', '/auth/methods'); } catch {}
  const mcpURL = location.origin + '/mcp';
  const tokens = tk.tokens.map(x => `<div><div><b>${esc(x.name)}</b> <code>${esc(x.prefix)}</code> <span class="small muted">${scopeLabel(x.scope)}</span>
      <div class="small muted">${x.expiresAt ? t('到期 {date}', {date: fmtDate(x.expiresAt)}) : t('永不过期')} · ${x.lastUsed ? t('最后使用 {when}', {when: ago(x.lastUsed)}) : t('从未使用')}</div></div>
      <button class="btn sm danger" onclick="revokeToken(${jsq('/tokens/' + x.id)},${jsq(x.name)})">${t('吊销')}</button></div>`).join('') || `<div class="muted">${t('还没有令牌')}</div>`;
  const apps = tk.apps.map(x => `<div><div><b>${esc(x.name)}</b> <span class="small muted">${esc(x.redirectHost)} · ${scopeLabel(x.scope)}</span>
      <div class="small muted">${x.lastUsed ? t('最后使用 {when}', {when: ago(x.lastUsed)}) : t('从未使用')}</div></div>
      <button class="btn sm danger" onclick="revokeToken(${jsq('/apps/' + x.id)},${jsq(x.name)})">${t('撤销授权')}</button></div>`).join('') || `<div class="muted">${t('还没有授权任何应用')}</div>`;
  const audit = au.entries.map(e => `<div><div><b>${esc(e.tool)}</b> <span class="muted">${esc(e.detail || '')}</span>
      <div class="small muted">${esc(e.actor || '')} · ${esc(e.via)} · ${ago(e.time)}${e.error ? ' · ' + t('失败：{err}', {err: esc(e.error)}) : ''}</div></div></div>`).join('') || `<div class="muted">${t('暂无记录')}</div>`;
  return `<div class="card"><h2>${t('访问令牌')}</h2><p class="muted small">${t('给智能体和自动化脚本使用的令牌，用来访问远程 MCP 地址 {url}。令牌只能看到账号级信息（电脑、空间、同步进度），看不到任何文件。', {url: `<code>${esc(mcpURL)}</code>`})}</p>
      <div class="row"><input id="tkName" placeholder="${t('令牌名称，例如：Claude Code')}" style="flex:1;min-width:180px" maxlength="40">
      <select id="tkScope" style="width:auto"><option value="read">${t('只读')}</option><option value="manage">${t('可管理')}</option></select>
      <select id="tkDays" style="width:auto"><option value="30">${t('30 天')}</option><option value="7">${t('7 天')}</option><option value="90">${t('90 天')}</option><option value="0">${t('永不过期')}</option></select>
      <button class="btn primary" onclick="createToken()">${t('创建令牌')}</button></div>
      <div id="newTok"></div><div class="list" style="margin-top:10px">${tokens}</div></div>
    <div class="card"><h2>${t('已授权的应用')}</h2><p class="muted small">${t('通过 OAuth 连接的应用，例如 Claude.ai 的自定义连接器。')}</p><div class="list">${apps}</div></div>
    ${m.sso ? `<div class="card"><h2>${t('单位账号')}</h2><p class="muted small">${t('绑定后可以用单位账号登录这个账号。')}</p><a class="btn" href="/api/v1/auth/oidc/start?link=1">${t('绑定单位账号')}</a></div>` : ''}
    ${m.password === false ? '' : `<div class="card"><h2>${t('修改密码')}</h2><p class="muted small">${t('修改后，其它浏览器会退出登录，还没用过的连接链接和配对码也会失效。已连接的电脑不受影响。')}</p>
      <div class="row"><input id="pwOld" type="password" autocomplete="current-password" placeholder="${t('现在的密码')}" style="flex:1;min-width:160px"><input id="pwNew" type="password" autocomplete="new-password" placeholder="${t('新密码（至少 10 位）')}" style="flex:1;min-width:160px">
      <button class="btn primary" onclick="changePassword()">${t('修改密码')}</button></div></div>`}
    <div class="card"><h2>${t('智能体操作记录')}</h2><p class="muted small">${t('智能体通过远程 MCP 执行的管理操作。')}</p><div class="list">${audit}</div></div>`;
}

async function changePassword() {
  try { await api('POST', '/account/password', {old: $('#pwOld').value, new: $('#pwNew').value}); toast(t('密码已修改')); $('#pwOld').value = $('#pwNew').value = ''; } catch (e) { toast(e.message); }
}

async function createToken() {
  const r = await api('POST', '/tokens', {name: $('#tkName').value, scope: $('#tkScope').value, days: +$('#tkDays').value}).catch(e => { toast(e.message); });
  if (!r) return;
  await pageDash();
  const cmd = `claude mcp add --transport http ferrynest ${location.origin}/mcp --header "Authorization: Bearer ${r.token}"`;
  $('#newTok').innerHTML = `<p class="small" style="margin-top:12px"><b>${t('请立即复制，令牌只显示这一次')}</b></p>
    <div class="link"><span>${esc(r.token)}</span><button class="btn sm primary" onclick="copy(${jsq(r.token)})">${t('复制')}</button></div>
    <p class="small muted" style="margin-top:10px">${t('在 Claude Code 中添加：')}</p><div class="link"><span>${esc(cmd)}</span></div>`;
}

async function revokeToken(path, name) {
  if (!confirm(t('确定吊销「{name}」吗？使用它的智能体会立即失去访问权限。', {name}))) return;
  try { await api('DELETE', path); toast(t('已吊销')); } catch (e) { toast(e.message); }
  pageDash();
}

async function adminExtra() {
  const [ac, pd, tk] = await Promise.all([api('GET', '/admin/access'), api('GET', '/admin/devices/pending'), api('GET', '/admin/tokens')]);
  const pending = pd.devices.map(d => `<div><div><span class="dot ${d.online ? 'on' : ''}"></span><b>${esc(d.name)}</b> <span class="small muted">${esc(d.username)} · ${esc(d.platform || '')} · ${ago(d.createdAt)}</span></div>
      <div class="row"><button class="btn sm primary" onclick="admitDevice(${jsq(d.id)},true,${jsq(d.name)})">${t('批准')}</button><button class="btn sm danger" onclick="admitDevice(${jsq(d.id)},false,${jsq(d.name)})">${t('拒绝')}</button></div></div>`).join('') || `<div class="muted">${t('没有等待批准的电脑')}</div>`;
  const toks = tk.tokens.map(x => `<div><div><b>${esc(x.name)}</b> <span class="small muted">${esc(x.username)} · ${x.type === 'app' ? t('应用') : t('令牌')} · ${esc(x.prefix)} · ${scopeLabel(x.scope)}</span>
      <div class="small muted">${x.lastUsed ? t('最后使用 {when}', {when: ago(x.lastUsed)}) : t('从未使用')}</div></div>
      <button class="btn sm danger" onclick="revokeToken(${jsq('/admin/tokens/' + x.id)},${jsq(x.name)})">${t('吊销')}</button></div>`).join('') || `<div class="muted">${t('还没有令牌')}</div>`;
  return `<div class="card"><h2>${t('访问控制')}</h2>
      <label><input type="checkbox" id="reqAppr" style="width:auto" ${ac.requireApproval ? 'checked' : ''}> ${t('新电脑需要管理员批准')}</label>
      <p class="small muted">${t('开启后，普通用户新连接的电脑要等管理员批准后才会开始同步。')}</p>
      <label><input type="checkbox" id="noPw" style="width:auto" ${ac.disablePasswordLogin ? 'checked' : ''} ${ac.ssoConfigured ? '' : 'disabled'}> ${t('只允许用单位账号登录（关闭密码登录）')}</label>
      <p class="small muted">${ac.ssoConfigured ? t('单位账号登录（SSO）：{issuer}', {issuer: esc(ac.ssoIssuer)}) : t('未配置单位账号登录（SSO）')}</p>
      <button class="btn primary" onclick="saveAccess()">${t('保存')}</button></div>
    <div class="card"><h2>${t('等待批准的电脑')}</h2><div class="list">${pending}</div></div>
    <div class="card"><h2>${t('所有访问令牌和应用')}</h2><div class="list">${toks}</div></div>`;
}

async function saveAccess() {
  try { await api('PATCH', '/admin/access', {requireApproval: $('#reqAppr').checked, disablePasswordLogin: $('#noPw').checked}); toast(t('已保存')); }
  catch (e) { toast(e.message); }
  pageDash();
}

async function admitDevice(id, ok, name) {
  if (!ok && !confirm(t('确定拒绝「{name}」吗？', {name}))) return;
  await api('POST', `/admin/devices/${encodeURIComponent(id)}/${ok ? 'approve' : 'reject'}`); toast(ok ? t('已批准') : t('已移除')); pageDash();
}

async function pageConsent() {
  let r; try { r = await api('GET', '/oauth/request' + location.search); } catch (e) {
    app.innerHTML = header() + `<div class="card center"><h1>${t('授权请求无效')}</h1><p class="muted">${esc(e.message)}</p></div>`; return; }
  app.innerHTML = header() + `<div class="card center"><h1>${t('授权「{app}」访问你的 FerryNest', {app: esc(r.clientName)})}</h1>
    <p class="muted">${t('授权后将跳转到 {host}。只有在你信任这个应用时才允许。', {host: `<b>${esc(r.redirectHost)}</b>`})}</p>
    <p>${t('它将可以查看你的电脑、空间和各电脑的同步进度。')}</p>
    ${r.manageAllowed ? `<label><input type="checkbox" id="mg" style="width:auto"> ${t('同时允许管理：把电脑加入空间、生成连接链接、邀请新用户（仅管理员）')}</label>` : ''}
    <p class="small muted">${t('它看不到任何文件名或文件内容，也不能删除空间或移除电脑。可以随时在「账号」中撤销授权。')}</p>
    <p class="small muted">${t('当前账号：{user}', {user: esc(r.username)})}</p>
    <div class="row" style="margin-top:14px"><button class="btn primary big" onclick="consent(true)">${t('允许')}</button><button class="btn big" onclick="consent(false)">${t('拒绝')}</button></div>
    <div class="err" id="err"></div></div>`;
}

async function consent(ok) {
  try {
    const r = await api('POST', '/oauth/consent', {query: location.search, approve: ok, manage: !!($('#mg') && $('#mg').checked)});
    location.href = r.redirect;
  } catch (e) { $('#err').textContent = e.message; }
}
