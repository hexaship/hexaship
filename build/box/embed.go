// Package boxfile carries the Containerfile of the Hexaship box image.
package boxfile

import _ "embed"

//go:embed Containerfile
var Containerfile []byte
