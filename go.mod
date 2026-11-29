module github.com/jians1/cf-tunnel

go 1.27.4

require (
	github.com/cloudflare/cloudflared v0.0.0
	github.com/google/uuid v1.6.0
	github.com/pkg/errors v0.9.1
	github.com/quic-go/quic-go v0.59.1
	github.com/rs/zerolog v1.20.0
	golang.org/x/net v0.62.0
	golang.org/x/sync v0.25.0
	gopkg.in/yaml.v3 v3.0.1
	zombiezen.com/go/capnproto2 v2.18.0+incompatible
)

require (
	github.com/kr/text v0.2.0 // indirect
	github.com/tinylib/msgp v1.6.4 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace github.com/cloudflare/cloudflared => ./third_party/cloudflared
