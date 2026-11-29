# Release Notes

## Unreleased

- Release HTTP/2 cancellation callbacks when connections finish, avoiding a waiting goroutine and retained runtime objects for every reconnect.
- Reuse 32 KiB copy buffers across HTTP responses and WebSocket forwarding; add an isolated HTTP response allocation benchmark.
- Reuse the prepared origin proxy, routing tables, and credential binding when constructing each QUIC runtime instead of building them twice.
- Update the connector version reported to Cloudflare from `2026.7.3` to `2026.11.2`, matching the [upstream release](https://github.com/cloudflare/cloudflared/releases/tag/2026.11.2).
- Read the full two-byte QUIC protocol version before decoding request metadata, including fragmented stream reads.
- Cancel pending QUIC reads when request bodies close while keeping the response writable. Restore HTTP upload framing from Content-Length and chunked metadata so the reverse proxy forwards request bodies correctly.
- Treat local QUIC read cancellation as normal closure so TCP responses finish without a reset when the origin closes first; preserve remote resets and write failures.
- Preserve QUIC registration and transport error causes, distinguish graceful unregister from failure, and close connections when opening the control stream fails.
- Honor the server's registration retry policy and minimum retry delay; explicit permanent rejection stops reconnect attempts while transport failures remain retryable.
- Remove deprecated feature advertisements and the unsupported datagram session capability.
- Limit Quick Tunnel provisioning responses to 1 MiB without limiting proxied traffic.
- Upgrade to Go 1.27.4, standard quic-go 0.59.1, golang.org/x/net 0.62.0, golang.org/x/crypto 0.59.0, and golang.org/x/sync 0.25.0. Remove unused indirect dependencies.
- Use MaxInt32 for HTTP/2 concurrent streams to avoid Go 1.27 falling back to the default limit.
- Keep the connector version separate from the cf-tunnel release version. These selected upstream fixes do not imply full cloudflared feature parity; automatic protocol fallback and protected Quick Tunnels remain outside this update.

## 0.1.0

This is the first usable release candidate of `cf-tunnel`.

### Included

- single-binary CLI entrypoint
- Quick Tunnel request client
- remote-managed Cloudflare Tunnel token mode
- local origin target parsing and reverse proxying
- host-aware local route matching for multiple public hostnames on one connector
- full Quick Tunnel main path using `quic` or `http2`
- WebSocket origin proxying for WS-based protocols
- compact release build using `CGO_ENABLED=0`, `-buildvcs=false`, `-trimpath`, and `-ldflags="-s -w"`

### Verified

- explicit `http2` Quick Tunnel to local origin
- explicit `quic` Quick Tunnel to local origin
- `auto` Quick Tunnel path selecting `quic`
- local WebSocket origin response through the tunnel path
- sing-box VLESS-over-WebSocket origin through both `http2` and `quic`
- `1GiB` file downloads through both `http2` and `quic` with matching SHA256
- remote-managed token tunnel to Cloudflare public hostname `test.910666.xyz`
- `256MiB` file downloads through both Quick Tunnel and remote-managed token tunnel with matching SHA256
- `256MiB` RSS smoke: token tunnel peak `21,484 KB`, Quick Tunnel peak `22,676 KB`
- dependency-trimmed runtime still passes real `http2` and `quic` end-to-end regression checks
- release binary size is `10,260,642 bytes` for `linux/amd64`

### Dependency Trimming Included

- removed management-path production dependencies including `go-jose`
- removed command-only production dependencies including `urfave/cli` and `fsnotify`
- removed production-path dependencies on:
  - `hello`
  - `ipaccess`
  - `socks`
  - `otel`
  - `gorilla/websocket`
  - `cloudflared/connection`
  - `cloudflared/tunnelrpc`
  - `cloudflared/tunnelrpc/quic`
  - `cloudflared/tunnelrpc/metrics`

### Remaining Large Runtime Surface

The main remaining protocol/runtime weight is concentrated in:

- `third_party/cloudflared/tunnelrpc/proto`
- `zombiezen.com/go/capnproto2`

### Known Limits

- normal full Quick Tunnel startup may be rate-limited by `api.trycloudflare.com`
- newly-created Quick Tunnel hostnames can have a short DNS or edge convergence window
- named tunnels and account login flows are not implemented
- Quick Tunnel and token mode use 4 HA connections by default
- token mode does not download or apply Cloudflare remote ingress rules; configure local `target` and `routes`

### Recommended Usage

Use normal Quick Tunnel startup directly:

```bash
go run ./cmd/app \
  --cf-edge-protocol=quic \
  --cf-tunnel-target=http://127.0.0.1:8080
```

Or use a remote-managed Cloudflare Tunnel token:

```bash
CF_TUNNEL_TOKEN='...' go run ./cmd/app \
  --cf-edge-protocol=quic \
  --cf-tunnel-target=http://127.0.0.1:8080
```
