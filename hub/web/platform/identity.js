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
 async function choose(node){
  selected=node;$('selected').textContent=node.name||node.node_uuid;$('operations').hidden=false;$('confirmUUID').value='';$('serial').replaceChildren();$('metadata').replaceChildren();$('certificates').replaceChildren();$('audits').replaceChildren();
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
  const version=++loadVersion;clearCredential();$('notice').textContent='读取身份状态…';
  try{const result=await request('/api/admin/identity/nodes?page='+page);if(version!==loadVersion)return;nodes=result||[];$('nodes').replaceChildren();$('page').textContent=String(page+1);$('previous').disabled=page===0;$('next').disabled=nodes.length<100;
   for(const node of nodes){const button=text('button',(node.name||'未命名节点')+'\n'+node.node_uuid+'\n'+node.auth_mode);button.className='node';button.type='button';button.dataset.uuid=node.node_uuid;button.style.whiteSpace='pre-wrap';button.addEventListener('click',()=>choose(node));$('nodes').append(button);}
   const current=selected&&nodes.find(n=>n.node_uuid===selected.node_uuid);if(current)await choose(current);else if(nodes.length)await choose(nodes[0]);else{selected=null;$('selected').textContent='暂无节点';$('metadata').replaceChildren();$('certificates').replaceChildren();$('audits').replaceChildren();$('operations').hidden=true;}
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
 $('refresh').addEventListener('click',refresh);$('hideToken').addEventListener('click',clearCredential);$('previous').addEventListener('click',()=>{if(page>0){page--;refresh();}});$('next').addEventListener('click',()=>{page++;refresh();});window.addEventListener('pagehide',clearCredential);refresh();
})();
