# Fabric 双引擎设计原型

2026-12-31 审阅通过。React Flow 13.1.0 优先，AntV X6 3.1.8 保留可切换对照；不是正式前端的技术选型/实施准入。两套真实画布适配器共享模拟草案状态、星型约束与节点检查器。健康模块独立，双击节点可打开诊断，历史趋势与多点矩阵联动。所有节点、地址、诊断结果是虚构，不调用 Hub、Agent 或真实网络。

## 复现

在本目录运行：

```sh
npm ci
npm run build
cd ..
python3 -m http.server 4173 --bind 127.0.0.1
```

浏览器打开 http://127.0.0.1:4173/fabric.html。初次安装依赖需要联网；构建后浏览器运行不依赖外部服务。构建输出 fabric.js、fabric.css、fabric.js.LEGAL.txt 在父目录，出于避免重复分发第三方编译产物未纳入版本控制。依赖版本由 package.json 与 lockfile 固定，npm 包的原有许可证和声明继续适用（X6 与 React Flow 为 MIT），须保留构建生成的许可通知。此独立包不发布 npm，也不进入产品构建。

## 源码参考与验证

参照当前生产实现 hub/web/router/router.go、hub/web/platform/fabric.{html,js}、hub/internal/fabric/{ipam,planner,acl,inspection,plan_store}.go 和 hub/web/fabric/orchestrator.go。现有拓扑为单核心 IPv4 星型，期望状态、实际观测、Agent 在线和握手新鲜度独立；核心与边缘连线不是端到端连通证明。多核心、Mesh、区域网关属规划。现有 plan/apply、成员检查、ACL、运行记录仅映射视觉语义，不调用实际接口。

已验证两套真实画布渲染、候选加入、引擎切换保持草案、缺公钥或链路阻止预演；React Flow 默认版双击 hk-edge 后诊断浮层、历史目标同步和模拟测通成功。所有测试为前端模拟；未验证实际网络、全量手势/移动端或生产安全。
