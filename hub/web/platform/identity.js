(()=>{
 'use strict';
 const $=id=>document.getElementById(id);
 let nodes=[],selected=null,page=0,busy=false,loadVersion=0;
 const text=(tag,value)=>{const el=document.createElement(tag);el.textContent=value==null?'—':String(value);return el;};
 const date=value=>value?new Date(value).toLocaleString():'—';
 async function request(url,body){
  const opts={credentials:'same-origin',cache:'no-store'};
  if(body){opts.method='POST';opts.headers={'Content-Type':'application/json'};const code=$('code').value.trim();if(code)opts.headers['X-2FA-Code']=code;opts.body=JSON.stringify(body);}
  const response=await fetch(url,opts);const result=await response.json().catch(()=>({}));
  if(!response.ok||result.status!=='success')throw new Error(result.message||`请求失败（${response.status}）`);
  return result.data;
 }
 function clearCredential(){$('credential').hidden=true;$('token').textContent='';}
 let candidateVersion=0,candidateRequest=null;
 function resetCandidate(available){
  candidateVersion++;if(candidateRequest)candidateRequest.abort();candidateRequest=null;
  $('candidatePanel').hidden=!available;$('candidateDetails').replaceChildren();$('candidateNotice').textContent=available?'尚未读取。':'';$('readCandidate').disabled=false;
 }
 function positiveInteger(value){return Number.isSafeInteger(value)&&value>0;}
 function candidateRows(data,node){
  if(!data||!positiveInteger(data.published_revision)||!Object.hasOwn(data,'receipt'))throw new Error('回执数据无效，拒绝展示。');
  const rows=[['已发布版本',data.published_revision]];
  if(data.receipt===null)return {notice:'尚未收到节点候选回执。',rows};
  const r=data.receipt;
  if(!r||r.version!==1||r.node_uuid!==node.node_uuid||r.mode!=='accepted_candidate_only'||!positiveInteger(r.revision)||r.revision>data.published_revision||typeof r.digest!=='string'||!/^[0-9a-f]{64}$/.test(r.digest)||!positiveInteger(r.received_at)||!Number.isFinite(new Date(r.received_at*1000).getTime())||!positiveInteger(r.audit_id)||!positiveInteger(r.publication_audit_id))throw new Error('回执数据与节点或状态不匹配，拒绝展示。');
  rows.push(['节点报告版本',r.revision],['候选完整摘要',r.digest],['Hub 首次记录时间',date(r.received_at*1000)],['发布审计编号',r.publication_audit_id],['回执审计编号',r.audit_id]);
  return {notice:r.revision===data.published_revision?'节点已报告当前候选；尚未确认实际应用。':'节点最近报告的是旧候选；尚未报告当前发布版本。',rows};
 }
 async function readCandidate(){
  if(!selected)return;
  const node=selected;resetCandidate(true);const version=candidateVersion;
  const controller=new AbortController();candidateRequest=controller;$('readCandidate').disabled=true;$('candidateNotice').textContent='正在读取候选回执…';
  const timer=setTimeout(()=>controller.abort(),12000);
  try{
   const response=await fetch(`/api/admin/config/nodes/${encodeURIComponent(node.node_uuid)}/receipt`,{credentials:'same-origin',cache:'no-store',signal:controller.signal});
   if(version!==candidateVersion||selected!==node)return;
   if(response.status===503)throw new Error('配置服务未启用或暂不可用，未取得回执。');
   if(response.status===404)throw new Error('该节点尚无已发布配置，未取得回执。');
   if(response.status===401||response.status===403)throw new Error('当前会话或节点身份不允许读取回执。');
   if(!response.ok)throw new Error('回执读取失败，请稍后重试。');
   const result=await response.json();if(version!==candidateVersion||selected!==node)return;
   if(result.status!=='success')throw new Error('回执读取失败，未取得有效状态。');
   const display=candidateRows(result.data,node);
   for(const [label,value]of display.rows)$('candidateDetails').append(text('dt',label),text('dd',value));
   $('candidateNotice').textContent=display.notice;
  }catch(error){
   if(version===candidateVersion&&selected===node){$('candidateDetails').replaceChildren();$('candidateNotice').textContent=error.name==='AbortError'?'读取超时或已取消，未取得回执。':error.message;}
  }finally{clearTimeout(timer);if(version===candidateVersion){candidateRequest=null;$('readCandidate').disabled=false;}}
 }
 let activeVersion=0,activeRequest=null;
 function resetActive(available){
  activeVersion++;if(activeRequest)activeRequest.abort();activeRequest=null;
  $('activePanel').hidden=!available;$('activeDetails').replaceChildren();$('activeNotice').textContent=available?'尚未读取活动报告。':'';$('readActive').disabled=false;
 }
 function activeRows(data,node){
  const bad=()=>{throw new Error('活动报告数据不匹配，拒绝展示。');};
  if(!data||!positiveInteger(data.published_revision)||!Object.hasOwn(data,'activity')||typeof data.report_may_be_stale!=='boolean'||typeof data.active_configuration_valid!=='boolean'||!Number.isSafeInteger(data.last_report_at)||data.last_report_at<0)bad();
  const rows=[['Hub 已发布版本',data.published_revision]];
  if(data.activity===null)return {notice:'未收到活动报告，不能确认应用。',rows};
  const a=data.activity,r=a.report,now=Math.floor(Date.now()/1000);
  if(a.node_uuid!==node.node_uuid||!r||r.version!==1||!positiveInteger(r.accepted_revision)||r.accepted_revision>data.published_revision||!Number.isSafeInteger(r.active_revision)||r.active_revision<0||r.active_revision>r.accepted_revision||!positiveInteger(a.received_at)||a.received_at>now+60||!positiveInteger(a.accepted_expires_at)||!positiveInteger(a.audit_id)||typeof a.serial_number!=='string'||!/^[0-9a-f]{32}$/.test(a.serial_number)||typeof a.certificate_fingerprint!=='string'||!/^sha256:[0-9a-f]{64}$/.test(a.certificate_fingerprint)||!Number.isSafeInteger(a.active_expires_at)||a.active_expires_at<0||data.last_report_at>now+60)bad();
  if(r.active_revision===0?(r.active_envelope_digest!==''||a.active_expires_at!==0):(!/^[0-9a-f]{64}$/.test(r.active_envelope_digest)||!positiveInteger(a.active_expires_at)))bad();
  const e=r.effective_monitoring;
  if(!e||!Number.isFinite(e.report_interval_seconds)||e.report_interval_seconds<1||!positiveInteger(e.basic_info_minutes))bad();
  const reasons={trust_update_required:'configuration_key_untrusted',active:'',accepted_not_applied:'',expired:'configuration_expired',apply_failed:'local_validation_failed',recovery_required:['local_state_unverifiable','history_recovery_required']};
  if(!Object.hasOwn(reasons,r.apply_status)||!(Array.isArray(reasons[r.apply_status])?reasons[r.apply_status].includes(r.failure_code):r.failure_code===reasons[r.apply_status])||r.apply_status==='active'&&r.active_revision===0||r.apply_status==='accepted_not_applied'&&r.active_revision!==0||r.apply_status==='expired'&&r.active_revision===0)bad();
  const expired=r.active_revision>0&&a.active_expires_at<=now;
  let notice={trust_update_required:'配置密钥已退役或撤销；节点报告使用本机参数，需要独立授权的信任更新或新配置。',active:'节点已报告应用；这是机器身份认证的自报，不是独立运行证明。',accepted_not_applied:'已接受但尚未应用；节点报告使用本机基础参数。',expired:'活动配置已过期；节点报告恢复本机基础参数。',apply_failed:'节点报告应用失败；请核查有效参数与本地日志。',recovery_required:'节点报告本地状态不可验证，需要受控恢复。'}[r.apply_status];
  if(expired)notice='活动配置已过期；旧报告不能证明目前已恢复基础参数。'+(r.apply_status==='expired'?' 节点已报告回退。':' '+notice);
  if(data.report_may_be_stale||data.last_report_at===0||now-data.last_report_at>600)notice='报告可能陈旧，不能确认当前运行状态。 '+notice;
  rows.push(['Agent 已接受版本',r.accepted_revision],['Agent 报告活动版本',r.active_revision||'尚未应用'],['已接受候选有效性',a.accepted_expires_at<=now?'已过期':'仍在有效期'],['报告的上报间隔',e.report_interval_seconds+' 秒'],['报告的基础信息间隔',e.basic_info_minutes+' 分钟'],['活动信封时间有效性',r.active_revision===0?'无活动信封':expired||!data.active_configuration_valid?'无效或已过期':'仍在有效期'],['最近心跳时间',data.last_report_at?date(data.last_report_at*1000):'未知（需重新报告）'],['状态变更记录时间',date(a.received_at*1000)],['应用失败代码',r.failure_code||'无'],['活动报告审计编号',a.audit_id]);
  if(Number.isSafeInteger(data.trust_generation))rows.push(['Hub 信任版本',data.trust_generation]);
  rows.push(['节点信任版本（自报）',Number.isSafeInteger(r.trust_generation)?r.trust_generation:'旧版未报告']);
  if(data.trust_update_required===true)notice='节点信任版本落后，需要离线更新。 '+notice;
  return {notice,rows};
 }
 async function readActive(){
  if(!selected)return;const node=selected;resetActive(true);const version=activeVersion;
  const controller=new AbortController();activeRequest=controller;$('readActive').disabled=true;$('activeNotice').textContent='正在读取活动报告…';
  const timer=setTimeout(()=>controller.abort(),12000);
  try{
   const response=await fetch(`/api/admin/config/nodes/${encodeURIComponent(node.node_uuid)}/active`,{credentials:'same-origin',cache:'no-store',signal:controller.signal});
   if(version!==activeVersion||selected!==node)return;
   if(!response.ok)throw new Error('活动报告未取得：服务、身份或网络暂不可用。');
   const result=await response.json();if(version!==activeVersion||selected!==node)return;
   if(result.status!=='success')throw new Error('未取得有效活动报告。');
   const display=activeRows(result.data,node);for(const [label,value]of display.rows)$('activeDetails').append(text('dt',label),text('dd',value));$('activeNotice').textContent=display.notice;
  }catch(error){if(version===activeVersion&&selected===node){$('activeDetails').replaceChildren();$('activeNotice').textContent=error.name==='AbortError'?'读取已取消或超时，活动状态未知。':error.message;}}
  finally{clearTimeout(timer);if(version===activeVersion){activeRequest=null;$('readActive').disabled=false;}}
 }

 async function choose(node){
 resetActive(true);
  resetCandidate(true);selected=node;$('selected').textContent=node.name||node.node_uuid;$('operations').hidden=false;$('confirmUUID').value='';$('serial').replaceChildren();$('metadata').replaceChildren();$('certificates').replaceChildren();$('audits').replaceChildren();
  for(const [label,value] of [['Node UUID',node.node_uuid],['认证模式',node.auth_mode],['状态一致性',node.integrity_ok?'正常':'数据库与外部账本不一致，已拒绝认证'],['当前连接',(node.connections||[]).join(', ')||'离线'],['最近成功续期',date(node.last_renewed_at)],['迁移 Grant',node.migration?`${node.migration.id} · ${node.migration.status} · 到期 ${date(node.migration.expires_at)}`:'—']]){$('metadata').append(text('dt',label),text('dd',value));}
  for(const cert of node.certificates||[]){
   const row=document.createElement('tr');const serial=text('td',cert.serial+(cert.serial===node.current_serial?'（当前登记）':'')+'\n'+cert.status);serial.style.whiteSpace='pre-wrap';
   const fingerprint=text('td',cert.fingerprint+'\nCA: '+cert.issuing_ca_id);fingerprint.style.whiteSpace='pre-wrap';
   const times=text('td',`签发 ${date(cert.issued_at)}\n生效 ${date(cert.not_before)}\n到期 ${date(cert.not_after)}\n剩余 ${(cert.remaining_seconds/3600).toFixed(1)} 小时`);times.style.whiteSpace='pre-wrap';row.append(serial,fingerprint,times);$('certificates').append(row);
   const option=text('option',cert.serial+' · '+cert.status);option.value=cert.serial;$('serial').append(option);
  }
  document.querySelectorAll('.node').forEach(el=>el.setAttribute('aria-pressed',String(el.dataset.uuid===node.node_uuid)));
  try{
   const audits=await request(`/api/admin/identity/nodes/${encodeURIComponent(node.node_uuid)}/audits`);
   if(selected!==node)return;
   const rows=[];for(const kind of ['machine','pki','enrollment'])for(const event of audits[kind]||[])rows.push({kind,...event});rows.sort((a,b)=>new Date(b.created_at)-new Date(a.created_at));
   for(const event of rows){const row=document.createElement('tr');row.append(text('td',date(event.created_at)),text('td',event.kind),text('td',event.actor||'—'),text('td',(event.event||event.event_type||'')+' · '+(event.detail||'')));$('audits').append(row);}
  }catch(error){$('notice').textContent=error.message;}
 }
 async function refresh(){
  const version=++loadVersion;clearCredential();resetCandidate(false);resetActive(false);$('notice').textContent='读取身份状态…';
  try{const result=await request('/api/admin/identity/nodes?page='+page);if(version!==loadVersion)return;nodes=result||[];$('nodes').replaceChildren();$('page').textContent=String(page+1);$('previous').disabled=page===0;$('next').disabled=nodes.length<100;
   for(const node of nodes){const button=text('button',(node.name||'未命名节点')+'\n'+node.node_uuid+'\n'+node.auth_mode);button.className='node';button.type='button';button.dataset.uuid=node.node_uuid;button.style.whiteSpace='pre-wrap';button.addEventListener('click',()=>choose(node));$('nodes').append(button);}
   const current=selected&&nodes.find(n=>n.node_uuid===selected.node_uuid);if(current)await choose(current);else if(nodes.length)await choose(nodes[0]);else{resetCandidate(false);resetActive(false);selected=null;$('selected').textContent='暂无节点';$('metadata').replaceChildren();$('certificates').replaceChildren();$('audits').replaceChildren();$('operations').hidden=true;}
   $('notice').textContent='状态已更新。证书可用性仍以每次实际认证结果为准。';
  }catch(error){$('notice').textContent=error.message;}
 }
 $('manage').addEventListener('submit',async event=>{
  event.preventDefault();if(busy||!selected)return;const node=selected;const action=$('action').value;
  if($('confirmUUID').value.trim()!==node.node_uuid){$('notice').textContent='请填写完整节点 UUID 确认操作。';return;}
  const body={action,confirm_uuid:node.node_uuid,reason:$('reason').value.trim()};if(action==='revoke-cert')body.serial=$('serial').value;if(action==='revoke-grant')body.grant_id=node.migration?node.migration.id:'';
  busy=true;$('apply').disabled=true;clearCredential();
  try{const result=await request(`/api/admin/identity/nodes/${encodeURIComponent(node.node_uuid)}/manage`,body);$('code').value='';$('reason').value='';await refresh();if(result&&result.token){$('token').textContent=result.token;$('credential').hidden=false;}$('notice').textContent='操作已完成并记录。';}catch(error){$('notice').textContent=error.message;}finally{busy=false;$('apply').disabled=false;}
 });
 $('readActive').addEventListener('click',readActive);window.addEventListener('pagehide',()=>resetActive(false));
 $('readCandidate').addEventListener('click',readCandidate);window.addEventListener('pagehide',()=>resetCandidate(false));
 $('refresh').addEventListener('click',refresh);$('hideToken').addEventListener('click',clearCredential);$('previous').addEventListener('click',()=>{if(page>0){page--;refresh();}});$('next').addEventListener('click',()=>{page++;refresh();});window.addEventListener('pagehide',clearCredential);refresh();
})();
