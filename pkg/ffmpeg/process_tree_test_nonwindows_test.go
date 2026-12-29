//go:build !windows

package ffmpeg

func pidAliveWindows(int) bool { return false }
