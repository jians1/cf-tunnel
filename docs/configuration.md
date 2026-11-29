# 配置参考

[返回 README](../README.md)

CLI 适合临时启动单条隧道，YAML 适合保存路由和多隧道配置。配置文件使用 `.yaml` 或 `.yml` 扩展名，字段采用 `snake_case`。

- [配置结构](#配置结构)
- [全局选项](#全局选项)
- [隧道选项](#隧道选项)
- [路由选项](#路由选项)
- [配置覆盖规则](#配置覆盖规则)

## 配置结构

单隧道使用顶层 `cf_tunnel`：

```yaml
cf_tunnel:
  edge_protocol: http2
  target: http://127.0.0.1:8080
```

多隧道使用 `tunnels` 列表，每项的 `name` 必须唯一，`cf_tunnel` 字段与单隧道相同：

```yaml
tunnels:
  - name: web
    cf_tunnel:
      edge_protocol: quic
      target: http://127.0.0.1:8080
  - name: api
    cf_tunnel:
      edge_protocol: http2
      target: http://127.0.0.1:9001
```

启动方式：

```bash
./cf-tunnel --config=./config.yaml
```

## 全局选项

这些 YAML 字段写在顶层，作用于整个进程。

| YAML | CLI | 默认值 | 含义 |
| --- | --- | --- | --- |
| — | `--config` | 空 | YAML 文件路径 |
| `log_level` | `--log-level` | `info` | `debug`、`info`、`warn`、`error` |
| `log_format` | `--log-format` | `text` | `text` 或 `json` |
| `health_listen` | `--health-listen` | `:9090` | 健康服务地址；空字符串关闭 |
| `shutdown_timeout` | `--shutdown-timeout` | `10s` | 退出等待上限，使用 `10s`、`1m` 等正数时长 |

## 隧道选项

YAML 字段写在 `cf_tunnel` 或 `tunnels[].cf_tunnel` 下。CLI 的 `--cf-*` 参数用于单隧道启动。

| YAML | CLI | 默认值 / 要求 | 含义 |
| --- | --- | --- | --- |
| `target` | `--cf-tunnel-target` | 必填 | 默认源站完整 URL |
| `edge_protocol` | `--cf-edge-protocol` | CLI 默认 `http2`；YAML 必填 | `http2` 或 `quic` |
| `ha_connections` | `--cf-ha-connections` | `4` | HA edge 连接数，`1`–`256` |
| `tunnel_token` | `--cf-tunnel-token` | YAML 默认为空；CLI 初始值来自 `CF_TUNNEL_TOKEN` | 有值时连接已有隧道，空值时创建 Quick Tunnel |
| `origin_server_name` | `--cf-origin-server-name` | 空 | 默认源站的 TLS SNI、证书名称及回源 Host 设置 |
| `origin_insecure_skip_verify` | `--cf-origin-insecure-skip-verify` | `false` | 默认源站是否跳过 TLS 证书校验 |
| `pass_host_header` | `--cf-pass-host-header` | `false` | 回源时使用入站 Host |
| `routes` | `--cf-route`（可重复） | 空 | 域名与路径路由 |
| `quick_service` | — | `https://api.trycloudflare.com` | Quick Tunnel 创建 API 地址 |

`target` 支持 `http://`、`https://`、`ws://`、`wss://`，并包含主机和可选端口，例如 `https://127.0.0.1:8443`。

`origin_server_name` 和 `origin_insecure_skip_verify` 作用于默认源站；路由的 TLS 行为由该路由自身的字段决定。`pass_host_header` 是路由可继承的隧道级设置。

## 路由选项

`routes` 是列表，每条规则支持以下字段：

| 字段 | 默认值 / 要求 | 含义 |
| --- | --- | --- |
| `path` | 必填 | 精确路径、尾部 `/*` 前缀，或 `/` 兜底 |
| `target` | 必填 | 此路由的源站 URL |
| `host` | 空 | 按公网 hostname 匹配；空值表示通用规则 |
| `strip_path_prefix` | `false` | 转发前移除匹配的路径前缀，保留查询参数；`/` 兜底保留原路径 |
| `origin_server_name` | 空 | 此路由的 TLS SNI、证书名称及回源 Host 设置 |
| `origin_insecure_skip_verify` | `false` | 此路由是否跳过 TLS 证书校验 |
| `pass_host_header` | 继承隧道级设置 | 此路由是否使用入站 Host |

同一域名范围内，精确路径和前缀路由各自唯一。前缀格式为 `/api/*`，同时匹配 `/api` 和 `/api/` 下的路径；`/` 是兜底规则。指定 `host` 的规则先于通用规则匹配，各组内优先选择精确路径，再选择最长前缀，最后选择兜底。路由示例见 [README](../README.md#路由规则)。

回源 Host 优先级：`pass_host_header: true` 时使用入站 Host，否则使用已设置的 `origin_server_name`，最后使用目标 URL 的 host。`host` 字段本身用于路由匹配。

### CLI 路由语法

```text
--cf-route='/path=url[,host=<hostname>][,strip_path_prefix=true|false][,origin_server_name=<name>][,origin_insecure_skip_verify=true|false][,pass_host_header=true|false]'
```

```bash
./cf-tunnel \
  --cf-tunnel-target=http://127.0.0.1:8080 \
  --cf-route='/api/*=http://127.0.0.1:9001,strip_path_prefix=true' \
  --cf-route='/secure/*=https://127.0.0.1:9443,host=secure.example.com,origin_server_name=origin.internal' \
  --cf-route='/ws/*=ws://127.0.0.1:10000,pass_host_header=true'
```

路由子选项使用上表中的完整字段名，并放在目标 URL 后面。对整条参数加引号，可让 shell 原样传递通配符和查询参数。

## 配置覆盖规则

程序先读取 CLI（包括 `CF_TUNNEL_TOKEN` 初始值），再加载 `--config`：

| 配置文件内容 | 最终行为 |
| --- | --- |
| 写了某个全局字段 | 该字段使用文件值，其余全局字段沿用 CLI 或默认值 |
| 写了 `cf_tunnel` | 单隧道配置整块使用文件内容，其中的 `edge_protocol`、`target` 必填 |
| 写了非空 `tunnels` | 进入多隧道模式，逐项使用列表中的隧道配置 |
| 只有全局字段 | 隧道配置继续使用 CLI |

文件中的隧道配置应包含所需的 `tunnel_token`。例如，设置了 `CF_TUNNEL_TOKEN`，同时加载下面这份文件，仍会创建 Quick Tunnel：

```yaml
cf_tunnel:
  edge_protocol: http2
  target: http://127.0.0.1:8080
```

这是因为整个 `cf_tunnel` 已由文件替换。连接已有隧道时，将 Token 放在该对象的 `tunnel_token` 中；文件权限可设置为 `600`。

完整模板：[单隧道](../examples/quick-tunnel.yaml) · [Token 与路由](../examples/token-with-routes.yaml) · [多隧道](../examples/multi-tunnel.yaml)。
