//go:build windows

package download

// Windows process liveness is treated conservatively because the platform does
// not expose Unix signal zero; canceled spools remain until an operator can
// verify the writer has stopped.
func downloadProcessAlive(pid int64) bool { return pid > 0 }

func downloadProcessGroupAlive(pid int64) bool { return downloadProcessAlive(pid) }
