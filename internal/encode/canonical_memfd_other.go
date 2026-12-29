//go:build !linux

package encode

import (
	"fmt"
	"os"

	"thirdcoast.systems/rewind/pkg/plugin"
)

// Native development builds do not have memfd. FFmpeg needs a seekable
// filename for libass. Keep this input private and unlink it on every exit.
func newAnonymousRenderAsset(name string, data []byte, childFD int) (*os.File, string, error) {
	if plugin.LiveIngest() != nil {
		return nil, "", fmt.Errorf("direct render requires anonymous file descriptor support for %q", name)
	}
	f, err := os.CreateTemp("", name+"-*")
	if err != nil {
		return nil, "", err
	}
	if _, err = f.Write(data); err != nil {
		closeRenderAsset(f)
		return nil, "", err
	}
	return f, f.Name(), nil
}

func closeRenderAsset(f *os.File) {
	_ = f.Close()
	_ = os.Remove(f.Name())
}
