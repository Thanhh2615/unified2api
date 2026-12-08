// Package buildinfo shares the executable version with HTTP handlers.
package buildinfo

// Version is set at link time via -ldflags "-X unified2api/internal/buildinfo.Version=...".
var Version = "dev"
