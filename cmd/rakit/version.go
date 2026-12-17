package main

// Version is the CLI version. It is overridden at build time:
//
//	go build -ldflags "-X main.Version=v0.4.0" ./cmd/rakit
var Version = "v0.10.1"
