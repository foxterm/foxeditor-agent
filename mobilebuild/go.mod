module github.com/foxterm/foxeditor-agent/mobilebuild

go 1.26.0

tool golang.org/x/mobile/cmd/gobind

require (
	github.com/foxterm/foxeditor-agent v0.0.0
	golang.org/x/mobile v0.0.0-20261210021432-8278c22f72ca
)

require (
	github.com/gorilla/websocket v1.5.3 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
)

replace github.com/foxterm/foxeditor-agent => ..
