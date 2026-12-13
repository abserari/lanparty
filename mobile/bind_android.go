//go:build android

package mobile

import (
	// Keep golang.org/x/mobile/bind in go.mod for gomobile bind builds without affecting desktop binaries.
	_ "golang.org/x/mobile/bind"
)
