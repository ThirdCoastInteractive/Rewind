package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDownloadResumesCompletedFragmentsWithoutStaleByteRange(t *testing.T) {
	dir := t.TempDir()
	retained := []string{"fourthwall_video.mp4.part", "fourthwall_video.mp4.ytdl",
		"fourthwall_video.info.json", "other.mp4.part-Frag12.part", "fourthwall_video.mp4.part-Frag12"}
	for _, name := range retained {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("keep"), 0600))
	}
	fragment := filepath.Join(dir, "fourthwall_video.mp4.part-Frag5824.part")
	require.NoError(t, os.WriteFile(fragment, []byte("interrupted fragment"), 0600))
	client := New()
	client.execFn = func(context.Context, string, ...string) ([]byte, []byte, error) {
		_, err := os.Stat(fragment)
		require.ErrorIs(t, err, os.ErrNotExist)
		for _, name := range retained {
			data, err := os.ReadFile(filepath.Join(dir, name))
			require.NoError(t, err)
			require.Equal(t, "keep", string(data))
		}
		return nil, nil, nil
	}
	require.NoError(t, client.Download(context.Background(), "https://example.test/video", dir))
}
