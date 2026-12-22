//go:build !embed

package web

import "io/fs"

// FS is nil in builds without -tags embed.
func FS() fs.FS { return nil }
