//go:build linux

package encode

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func newAnonymousRenderAsset(name string, data []byte, childFD int) (*os.File, string, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, "", fmt.Errorf("create anonymous render asset %q: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return nil, "", fmt.Errorf("write anonymous render asset %q: %w", name, err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		_ = f.Close()
		return nil, "", err
	}
	return f, fmt.Sprintf("/proc/self/fd/%d", childFD), nil
}

func closeRenderAsset(f *os.File) { _ = f.Close() }
