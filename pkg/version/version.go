// Package version holds build-time metadata injected via ldflags.
//
//	go build -ldflags "-X github.com/kerynex/kerynex-server/pkg/version.GitVersion=v1.0.0"
package version

// GitVersion is set at build time via -ldflags.
var GitVersion = "dev"
