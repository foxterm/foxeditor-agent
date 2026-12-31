//go:build tools

// Package mobilebuild exists only to pin the Go Mobile toolchain and the local
// client module used by scripts/build-client.sh.
package mobilebuild

import (
	_ "github.com/foxterm/foxeditor-agent/agent"
	_ "golang.org/x/mobile/cmd/gobind"
)
