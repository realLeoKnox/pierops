// Offline UI examples only. No fetch, cookie, storage or real machine data.
// Values are selected fields for rendering, never a production API fallback.
const at = "2026-12-01T00:10:00Z";
const start = "2026-12-01T00:00:00Z";
const admin = "/api/admin";
const a = "demo-a", b = "demo-b";
const user = {uuid:"demo-user", username:"demo", access_role:"operator"};
const file = {uuid:b, name:"Archive", online:true, actions:["file.read"], modules:["ops"], capabilities:["file.read"]};
const node = {uuid:a, name:"Atlas", online:true, actions:["node.read","terminal.open"], modules:["monitoring","terminal"], capabilities:["terminal.open"]};
const scope = {role:"operator", generated_at:at, modules:["dashboard","account","monitoring","terminal","ops"]};
const policy = {user, version:3, grants:[{client_uuid:a,action:"node.read"},{client_uuid:a,action:"terminal.open"},{client_uuid:b,action:"file.read"}]};
const envelope = data => ({status:"success",data});
const get = (path,data) => ({method:"GET",path,status:200,body:envelope(data)});
const post = (path,request,data) => ({method:"POST",path,request,status:200,body:envelope(data)});
const error = (status,message) => ({status,body:{status:"error",message}});
const probe = {entity_id:a,metric_key:"ping.latency_ms",unit:"ms"};
const query = post(admin+"/monitoring/query", {
  entity_ids:[a], metric_keys:["cpu.usage"], task_ids:[7,8], start, end:at, max_points:20
}, {start,end:at,generated_at:at,interval_ms:60000,series:[
  {entity_id:a,metric_key:"cpu.usage",unit:"%",count:0,reason:"no_samples",points:[]},
  {...probe,task_id:7,current_protocol:"tcp",count:3,points:[
    {bucket:"2026-12-01T00:02:00Z",value:0,loss:0,count:1},
    {bucket:"2026-12-01T00:04:00Z",value:null,loss:100,reason:"all_failed",count:1},
    {bucket:"2026-12-01T00:06:00Z",value:12,loss:0,loss_approximate:true,count:1}
  ]},
  {...probe,task_id:8,current_protocol:"icmp",count:0,points:[],history_after:"2026-12-01T00:07:30Z",reason:"history_boundary"}
]});
const fixtures = {
  guest:{method:"GET",path:"/api/me",status:200,body:{logged_in:false,username:"Guest"}},
  publicNodes:get("/api/nodes",[{uuid:a,name:"Atlas",region:"lab"}]),
  me:{method:"GET",path:"/api/me",status:200,body:{...user,logged_in:true,"2fa_enabled":true}},
  factor:get(admin+"/2fa/status",{username:user.username,enabled:true}),
  terminalBlocked:{method:"POST",path:admin+"/client/"+a+"/terminal/prepare",...error(409,"Terminal unavailable")},
  summary:get(admin+"/dashboard/summary",{...scope,total_nodes:2,online_nodes:2,offline_nodes:0,
    nodes:[{...node,cpu_usage:0,updated_at:at},file]}),
  unavailable:get(admin+"/access/capabilities?node="+a,{...scope,modules:["dashboard","account","monitoring","terminal"],
    nodes:[{...node,readiness:{"node.read":"hub_read","terminal.open":"key_mismatch"}}]}),
  probes:get(admin+"/monitoring/probes/"+a,{entity_id:a,tasks:[{task_id:7,current_protocol:"tcp"},{task_id:8,current_protocol:"icmp"}],next_after:0}),
  history:query,
  forbidden:{...query,request:{...query.request,entity_ids:[a,b]},...error(403,"Monitoring scope unavailable")},
  fileList:{method:"POST",path:"/api/rpc2",request:{jsonrpc:"2.0",id:1,method:"admin:fileList",params:{uuid:b,path:"/demo"}},
    status:200,body:{jsonrpc:"2.0",id:1,result:[]}},
  // Independent owner scenarios, never merge these into the operator store.
  ownerPolicy:get(admin+"/access/users/"+user.uuid,policy),
  stalePolicy:{method:"PUT",path:admin+"/access/users/"+user.uuid,
    request:{expected_version:2,role:"viewer",grants:[]},...error(409,"policy version conflict, reload before saving")},
  containers:get(admin+"/client/"+a+"/docker/containers",[{id:"demo-container",short_id:"demo",names:["example"],image:"example:local",state:"running"}]),
  grantsDisabled:get(admin+"/enrollment/grants",{pki_enabled:false,grants:[]}),
  observedDenied:get(admin+"/fabric/nodes/"+a+"/status",{
    node_uuid:a,planned_state:"configured",planned_note:"配置不能证明内核收敛",observed:{status:"permission_denied"}
  }),
  identities:get(admin+"/identity/nodes?page=0",[]),
  audit:get(admin+"/audit/events",{items:[],total:0,limit:20,offset:0}),
  acknowledged:get(admin+"/fabric/networks/1/alerts",[{id:5,network_id:1,node_uuid:a,kind:"example",count:1,hits:2,
    first_seen:start,last_seen:at,last_snapshot:9,acknowledged_at:at}]),
  noStore:{...query,...error(503,"Metric store unavailable")}
};

export const scenarios = Object.freeze(Object.keys(fixtures));
export function fixture(name) {
  if (!Object.hasOwn(fixtures,name)) throw new Error("Unknown offline scenario");
  return structuredClone(fixtures[name]);
}
