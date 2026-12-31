import React,{useState,useEffect,useRef,useCallback} from 'react';
import {createRoot} from 'react-dom/client';
import {ReactFlow,ReactFlowProvider,Background,Controls,MiniMap,Handle,Position,useReactFlow} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
function FabricNode({data,selected}){return <div className={'rf-device '+(selected?'selected':'')}><Handle id="top" type="target" position={Position.Top}/><div className="rf-title"><span className={"rf-dot "+data.health}/>{data.name}</div><div className="rf-role">{data.role.toUpperCase()} · {data.ip}</div><div className="rf-sub">WireGuard · pf0</div><div className="rf-health">{{healthy:"健康",warning:"观测警告",unknown:"未知 / 未观测"}[data.health]}</div><Handle id="bottom" type="source" position={Position.Bottom}/></div>}
const nodeTypes={device:FabricNode};
export function mountFlow(el,api){
 let controls={};const root=createRoot(el);
 function App(){const flow=useReactFlow();const toNodes=()=>api.snapshot().nodes.map(n=>({id:n.id,position:{x:n.x,y:n.y},type:'device',data:n,selected:n.id===api.snapshot().selected}));const toEdges=()=>api.snapshot().links.map(l=>({id:'edge-'+l[0]+'-'+l[1],source:l[0],sourceHandle:'bottom',target:l[1],targetHandle:'top',type:'smoothstep',label:'WG',style:{stroke:'#6386dc',strokeWidth:2}}));
 const [nodes,setNodes]=useState(toNodes),[edges,setEdges]=useState(toEdges);const redraw=()=>{setNodes(toNodes());setEdges(toEdges())};controls={draw:redraw,fit:()=>flow.fitView({padding:.18,maxZoom:1.25}),zoom:d=>d>0?flow.zoomIn():flow.zoomOut(),dropPoint:e=>flow.screenToFlowPosition({x:e.clientX,y:e.clientY})};
 return <ReactFlow nodes={nodes} edges={edges} nodeTypes={nodeTypes} fitView minZoom={.4} maxZoom={2} onNodesChange={changes=>setNodes(ns=>changes.applyTo(ns))} onNodeClick={(e,n)=>api.select(n.id,false)} onNodeDoubleClick={(e,n)=>api.openHealth(n.id)} onNodeDragStop={(e,n)=>api.position(n.id,n.position.x,n.position.y)} onConnect={c=>{api.connect(c.source,c.target);redraw()}} isValidConnection={c=>api.canConnect(c.source,c.target)} nodesConnectable nodesDraggable deleteKeyCode={null} proOptions={{hideAttribution:false}} colorMode={api.snapshot().dark?'dark':'light'}><Background gap={16} size={1}/><Controls showInteractive={false}/><MiniMap pannable zoomable nodeColor="#6386dc" style={{width:105,height:66}}/></ReactFlow>}
 root.render(<ReactFlowProvider><App/></ReactFlowProvider>);return {draw:()=>controls.draw?.(),fit:()=>controls.fit?.(),zoom:d=>controls.zoom?.(d),dropPoint:e=>controls.dropPoint?.(e)||{x:300,y:170},dispose:()=>root.unmount()}
}
