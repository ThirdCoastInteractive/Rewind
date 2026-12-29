//go:build !linux

package uploadretention

import "os"

// The deployed workers run on Linux. Fail closed without a reliable link count.
func singleLink(os.FileInfo) bool { return false }
