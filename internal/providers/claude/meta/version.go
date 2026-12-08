package meta

import _ "embed"

//go:embed VERSION
var Version string

//go:embed CHANGELOG.md
var Changelog string
