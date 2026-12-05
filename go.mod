module github.com/xtaci/kcp-go/v5

go 1.26.2

require (
	github.com/emmansun/gmsm v0.45.3
	github.com/juju/ratelimit v1.0.2
	github.com/klauspost/reedsolomon v1.14.2
	github.com/pion/transport/v5 v5.1.5
	github.com/pkg/errors v0.9.1
	github.com/puzpuzpuz/xsync/v4 v4.5.1
	github.com/stretchr/testify v1.12.1
	github.com/xtaci/lossyconn v1.1.1
	github.com/xtaci/xlib-go v0.0.0-00010101000000-000000000000
	golang.org/x/crypto v0.59.0
	golang.org/x/net v0.63.0
	golang.org/x/sys v0.50.0
)

require (
	github.com/klauspost/cpuid/v2 v2.4.2 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	gopkg.in/check.v1 v1.0.0-20201130134442-10cb98267c6c // indirect
)

replace github.com/xtaci/xlib-go => github.com/rbqvq/xlib-go v0.0.0-20261205100815-395293661189
