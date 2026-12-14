# keepalived-panel

轻量级网页版 Keepalived 高可用 VIP 管理面板（Go + Alpine + Keepalived），原生支持 **`linux/amd64`**（飞牛 fnOS / x86 NAS）与 **`linux/arm64`**（群晖 ARM64 NAS）。

## 核心特性
- **多业务 VIP 管理**：支持在一个面板内管理多个高可用业务（如 RustDesk、Nginx/NPM、Web 服务），内置快捷模板。
- **VRRP 单播防脑裂**：强制单播心跳（适配家庭路由器与群晖 Open vSwitch），自动探测宿主机网卡。
- **一键主备同步 & 脑裂告警**：可选填写对端面板地址，同屏查看双机状态并一键推送配置，自动检测双主脑裂。
- **维护模式平滑切流**：一键将业务切给备机，重启/升级主机零中断。
- **Qmsg 酱切换通知**：发生 `MASTER` / `BACKUP` / `FAULT` 状态变化时实时推送 QQ / QQ 群消息，并支持通用 Webhook。

## 快速部署（Docker Compose）

在飞牛 Docker / 群晖 Container Manager 中新建项目，粘贴 `docker-compose.example.yml` 并修改 `PANEL_PASSWORD` 与 `NODE_NAME`：

```yaml
services:
  keepalived-panel:
    container_name: keepalived-panel
    image: ghcr.io/aland685/keepalived-panel:latest
    network_mode: host
    cap_add:
      - NET_ADMIN
      - NET_BROADCAST
      - NET_RAW
    environment:
      - TZ=Asia/Shanghai
      - PANEL_PORT=18080
      - PANEL_PASSWORD=请改为你的管理密码
      - NODE_NAME=飞牛NAS
    volumes:
      - ./data:/data
    restart: unless-stopped
```

启动后访问 `http://<NAS内网IP>:18080` 登录配置即可。
