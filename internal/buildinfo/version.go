// Package buildinfo shares the executable version with HTTP handlers.
package buildinfo

// Version is set at link time via -ldflags "-X unified2api/internal/buildinfo.Version=...".
var Version = "dev"

// Channel is set at link time by release builds (for example "production").
// An empty string indicates a local or source build.
var Channel = ""
