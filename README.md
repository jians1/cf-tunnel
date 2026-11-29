# cf-tunnel

轻量 Cloudflare Tunnel 客户端，使用单个 Go 二进制将本地 HTTP、HTTPS 和 WebSocket 服务接入 Cloudflare。项目围绕转发链路、连接稳定性和资源占用进行裁剪与优化。

- **Quick Tunnel**：启动后获得 `*.trycloudflare.com` 临时地址。
- **Token 隧道**：连接已有的 Cloudflare Tunnel，使用自己的公网域名。
- **灵活转发**：支持 HTTP/2、QUIC、域名与路径路由，以及一个进程运行多条隧道。

[快速开始](#快速开始) · [配置与路由](#配置与路由) · [多隧道](#多隧道) · [运行与排障](#运行与排障) · [开发与验证](#开发与验证) · [配置参考](docs/configuration.md)

## 快速开始

### 构建

在仓库目录执行，Go 版本以 [go.mod](go.mod) 为准，当前为 **1.27.4**：

```bash
go build -buildvcs=false -o cf-tunnel ./cmd/app
./cf-tunnel --help
```

### 启动 Quick Tunnel

假设本地服务监听在 `127.0.0.1:8080`：

```bash
./cf-tunnel --cf-tunnel-target=http://127.0.0.1:8080
```

启动日志会输出公网 URL。默认通过 `http2` 连接 Cloudflare，使用 QUIC 时加上 `--cf-edge-protocol=quic`：

```bash
./cf-tunnel \
  --cf-edge-protocol=quic \
  --cf-tunnel-target=http://127.0.0.1:8080
```

源站地址支持 `http://`、`https://`、`ws://` 和 `wss://`。例如 WebSocket 服务：

```bash
./cf-tunnel --cf-tunnel-target=ws://127.0.0.1:10000
```

### 连接已有隧道

准备好 Cloudflare 管理的隧道 Token，并在 Cloudflare 侧将公网域名关联到该隧道：

```bash
export CF_TUNNEL_TOKEN='替换为你的隧道 Token'
./cf-tunnel --cf-tunnel-target=http://127.0.0.1:8080
```

Token 用于注册隧道；本地的 `target` 和 `routes` 决定请求转发到哪个源站。纯 CLI 启动时，也可用 `--cf-tunnel-token` 指定 Token。

## 配置与路由

长期运行或管理多个后端时，使用 YAML 更方便。将以下内容保存为 `config.yaml`：

```yaml
log_level: info
health_listen: "127.0.0.1:9090"

cf_tunnel:
  edge_protocol: quic
  target: http://127.0.0.1:8080
  routes:
    - path: /api/*
      target: http://127.0.0.1:9001
      strip_path_prefix: true
    - path: /ws/*
      target: ws://127.0.0.1:10000
```

```bash
./cf-tunnel --config=./config.yaml
```

这份配置将 `/api/users?x=1` 转发到 `9001` 的 `/users?x=1`，将 `/ws` 及其子路径转发到 WebSocket 后端，其余请求转发到 `8080`。

**配置文件中的 `cf_tunnel` 会整块替换命令行隧道参数。** 请在文件中填写 `edge_protocol` 和 `target`；使用已有隧道时，同时填写 `tunnel_token`。字段、默认值和覆盖规则见[配置参考](docs/configuration.md)。

### 按域名分流

在路由中增加 `host`，即可让同一条隧道服务多个公网域名：

```yaml
cf_tunnel:
  tunnel_token: "REPLACE_WITH_YOUR_TUNNEL_TOKEN"
  edge_protocol: quic
  target: http://127.0.0.1:8080
  routes:
    - host: api.example.com
      path: /
      target: http://127.0.0.1:9001
    - host: ws.example.com
      path: /
      target: ws://127.0.0.1:10000
```

将两个公网域名关联到同一条 Cloudflare Tunnel 后，它们分别转发到 `9001` 和 `10000`。含 Token 的配置文件可用 `chmod 600 config.yaml` 限制读取权限。

### 路由规则

| `path` | 匹配范围 |
| --- | --- |
| `/health` | 精确路径 `/health` |
| `/api/*` | `/api` 及其子路径，如 `/api/users` |
| `/` | 当前域名范围内的兜底路由 |

匹配顺序为：指定 `host` 的规则优先，其次是通用规则；各组内按**精确路径 → 最长前缀 → `/` 兜底**选择。最终未命中的请求使用隧道的 `target`。

`strip_path_prefix: true` 会在回源前移除匹配的路径前缀，保留查询参数。CLI 同样支持重复指定路由：

```bash
./cf-tunnel \
  --cf-tunnel-target=http://127.0.0.1:8080 \
  --cf-route='/api/*=http://127.0.0.1:9001,strip_path_prefix=true' \
  --cf-route='/ws/*=ws://127.0.0.1:10000'
```

### 回源 Host、TLS 与转发头

路由的 `host` 用于选择后端。实际回源 `Host` 按以下顺序确定：

1. `pass_host_header: true`：使用入站请求的 Host。
2. 设置了 `origin_server_name`：使用该名称。
3. 其余情况：使用目标 URL 的 host，包括端口。

`origin_server_name` 同时用于 HTTPS/WSS 的 TLS SNI 和证书名称校验。默认源站的 TLS 设置写在 `cf_tunnel` 下，各路由的 TLS 设置写在对应 `routes[]` 内；路由的 `pass_host_header` 默认继承隧道级设置。

回源时，`X-Forwarded-Host` 记录入站 Host，`X-Forwarded-Proto` 设置为 `https`。普通 HTTP 请求还会从 `CF-Connecting-IP`、`X-Forwarded-For`、`X-Real-IP` 依次提取有效的客户端 IP，并规范化这三个转发头。

可直接修改仓库模板：

| 模板 | 用途 |
| --- | --- |
| [quick-tunnel.yaml](examples/quick-tunnel.yaml) | 单条 Quick Tunnel |
| [token-with-routes.yaml](examples/token-with-routes.yaml) | Token、域名与路径路由、独立 TLS 设置 |
| [multi-tunnel.yaml](examples/multi-tunnel.yaml) | 多条隧道 |

## 多隧道

使用顶层 `tunnels` 列表，每条隧道设置唯一名称和独立的 `cf_tunnel`。将以下内容保存为 `multi.yaml`：

```yaml
health_listen: "127.0.0.1:9090"

tunnels:
  - name: web
    cf_tunnel:
      edge_protocol: quic
      target: http://127.0.0.1:8081

  - name: websocket
    cf_tunnel:
      edge_protocol: http2
      target: ws://127.0.0.1:10000
```

```bash
./cf-tunnel --config=./multi.yaml
```

运行后会创建两条 Quick Tunnel。需要使用已有隧道时，在对应的 `cf_tunnel` 中填写 `tunnel_token`。

多隧道共用日志、健康检查和进程生命周期，隧道之间按 5 秒间隔启动。一条隧道最终失败时，进程会停止其余隧道并返回错误；需要独立重启策略时，可分别运行进程。

## 运行与排障

### 状态接口

健康服务默认监听 `:9090`。可通过 `health_listen: "127.0.0.1:9090"` 绑定本机，或通过 `health_listen: ""` 关闭；对应 CLI 参数为 `--health-listen`。

| 接口 | 返回内容 |
| --- | --- |
| `GET /live` | 健康服务运行时返回 `200` |
| `GET /ready` | 所有隧道状态均为 `ready` 时返回 `200`，其余为 `503` |
| `GET /status` | JSON 状态，包括隧道名、协议、源站和 Quick Tunnel URL |

```bash
curl -fsS http://127.0.0.1:9090/ready
curl -fsS http://127.0.0.1:9090/status

# 单隧道的临时公网地址
curl -fsS http://127.0.0.1:9090/status | jq -r '.tunnel.quick_tunnel_url'

# 多隧道的名称、状态与临时公网地址
curl -fsS http://127.0.0.1:9090/status \
  | jq -r '.tunnels[] | [.name, .status, .quick_tunnel_url] | @tsv'
```

就绪状态反映隧道注册进度；源站可用性可通过公网 URL 发起实际请求验证。

### 连接与资源

每条隧道默认建立 **4 条 HA edge 连接**，由 `ha_connections` 或 `--cf-ha-connections` 调整，范围为 `1`–`256`。资源受限时可评估较少连接数，同时考虑连接冗余。

已运行连接发生可重试故障时，会更换 edge 地址并退避重连，继续使用当前隧道。单条连接连续重试超过默认 5 次，或注册收到明确的不可重试错误时，错误会向上传递并停止进程。长期运行可交由 systemd 等进程管理器重启。

日志级别通过 `log_level` / `--log-level` 设置；排障使用 `debug`，日志采集可设置 `log_format: json`。收到退出信号后开始关闭，默认等待上限为 `10s`，由 `shutdown_timeout` 控制。

### 常见问题

| 现象 | 检查方向 |
| --- | --- |
| 创建 Quick Tunnel 返回 `429` / `1015` | API 限流，稍后重试；反复重启会再次申请隧道 |
| 刚获得的临时地址访问失败 | 等待域名解析和 edge 生效，再发起小请求验证 |
| Token 隧道未连接 | 检查 Token、网络及注册错误日志；YAML 模式将 Token 写入对应 `cf_tunnel` |
| 路由落到默认源站 | 检查公网 Host、路径及路由优先级 |
| HTTPS/WSS 回源证书错误 | 检查证书信任链与 `origin_server_name` 是否匹配 |
| 应用生成的外链或 WebSocket 地址不正确 | 检查 `pass_host_header` 和后端对转发头的处理 |

## 开发与验证

### 测试与构建

```bash
./scripts/ci.sh           # 全量测试并构建 linux/amd64

go test -race ./...       # 竞态检查
go vet ./...              # 静态检查

GOARCH=arm64 ./scripts/build-release.sh
```

发布构建使用 `CGO_ENABLED=0`、`-trimpath` 和 `-ldflags="-s -w"`，产物位于 `dist/`，包含二进制、SHA-256 校验文件和构建清单。文件名采用 `cf-tunnel-<VERSION>-<GOOS>-<GOARCH>`。

### 分配基准

```bash
go test ./internal/cftunnel/origin -run '^$' \
  -bench BenchmarkProxyHTTPResponseCopy -benchmem -count=3
```

基准使用 1 KiB 和 256 KiB 的内存响应，比较 HTTP 转发的 `B/op`、`allocs/op` 和耗时。实际吞吐、CPU 和 RSS 则结合网络压测评估。

### 端到端验证

| 脚本 | 验证内容 | 额外条件 |
| --- | --- | --- |
| [run_configfile_smoke.sh](scripts/e2e/run_configfile_smoke.sh) | 单/多隧道配置和 HTTP 转发 | 可创建真实 Quick Tunnel |
| [run_pass_host_header_smoke.sh](scripts/e2e/run_pass_host_header_smoke.sh) | 回源 Host 与转发头 | 可创建真实 Quick Tunnel |
| [run_trycloudflare_ab.sh](scripts/e2e/run_trycloudflare_ab.sh) | HTTP/2 与 QUIC 吞吐、RSS | Quick Tunnel、`sing-box` |
| [run_trycloudflare_stability_5m.sh](scripts/e2e/run_trycloudflare_stability_5m.sh) | 连续探测与下载稳定性 | Quick Tunnel、`sing-box` |

```bash
./scripts/e2e/run_configfile_smoke.sh
./scripts/e2e/run_pass_host_header_smoke.sh
./scripts/e2e/run_trycloudflare_ab.sh http2 1
./scripts/e2e/run_trycloudflare_ab.sh quic 1
```

`sing-box` 路径通过 `SING_BOX_BIN` 指定，默认 `/root/.local/bin/sing-box`。吞吐与稳定性脚本的结果保存在 `${TMPDIR:-/tmp}/cfqt-e2e/`。

## 版本信息

项目发布版本由 [VERSION](VERSION) 管理，当前为 `0.1.0`；向 Cloudflare 上报的 connector 版本为 `2026.11.2`，定义在 [connection_options_runtime.go](internal/cftunnel/runtime/connection_options_runtime.go)。二者分别用于项目发布和 connector 标识。

具体功能与修复记录见 [RELEASE_NOTES.md](RELEASE_NOTES.md)，依赖版本见 [go.mod](go.mod)。
