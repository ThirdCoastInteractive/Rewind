//go:build windows

package storage

import (
	"golang.org/x/sys/windows"
)

func diskUsage(root string) (uint64, uint64, error) {
	path, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0, err
	}
	var freeAvailable, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(path, &freeAvailable, &total, &free); err != nil {
		return 0, 0, err
	}
	return total, freeAvailable, nil
}
