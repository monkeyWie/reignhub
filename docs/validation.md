# 验证入口

当前验证命令和范围选择见 [工程验证规范](engineering/validation.md)，持续集成及发布产物见 [CI 与 Release](ci-and-releases.md)。两个 Go module 分别运行检查；客户端统一由根目录 `scripts/build.sh` 构建，默认输出到根目录 `dist/`。

原生 TCP 连接和隔离 NAT 的验证步骤见 [TCP P2P](tcp-p2p.md)。

## 设备服务

Go 和 Worker 都需要按 [一致性规范](engineering/service-parity.md) 验证公共契约。Go 默认 HTTP/API/WebSocket 为 26330/TCP，TCP/UDP 探测均为 26331；端口可配置。服务包检查必须包含 Web 资产、身份持久化、探测和失败后恢复，不能只检查二进制启动。
