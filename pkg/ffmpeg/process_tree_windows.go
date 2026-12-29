//go:build windows

package ffmpeg

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	treeErr := terminateDescendantProcesses(uint32(cmd.Process.Pid))
	taskkill := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	taskkill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	err := taskkill.Run()
	if err == nil {
		return treeErr
	}
	// 128 is "process not found": the tree is already gone.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 {
		return treeErr
	}
	if !pidAliveWindows(cmd.Process.Pid) {
		return treeErr
	}
	if killErr := cmd.Process.Kill(); killErr == nil || errors.Is(killErr, os.ErrProcessDone) {
		return treeErr
	}
	return errors.Join(err, treeErr)
}

func terminateDescendantProcesses(root uint32) error {
	entries, err := processEntries()
	if err != nil {
		return err
	}
	children := make(map[uint32][]uint32, len(entries))
	for _, entry := range entries {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	var descendants []uint32
	visited := map[uint32]bool{root: true}
	var visit func(uint32)
	visit = func(parent uint32) {
		for _, child := range children[parent] {
			if child == 0 || visited[child] {
				continue
			}
			visited[child] = true
			visit(child)
			descendants = append(descendants, child)
		}
	}
	visit(root)
	var result error
	for _, pid := range descendants {
		handle, openErr := syscall.OpenProcess(syscall.PROCESS_TERMINATE|syscall.SYNCHRONIZE, false, pid)
		if openErr != nil {
			if errors.Is(openErr, syscall.Errno(87)) {
				continue
			}
			result = errors.Join(result, openErr)
			continue
		}
		terminateErr := syscall.TerminateProcess(handle, 1)
		if terminateErr == nil {
			state, waitErr := syscall.WaitForSingleObject(handle, 5_000)
			if waitErr != nil {
				result = errors.Join(result, waitErr)
			} else if state != syscall.WAIT_OBJECT_0 {
				result = errors.Join(result, errors.New("timed out waiting for descendant process to exit"))
			}
		}
		_ = syscall.CloseHandle(handle)
		if terminateErr != nil {
			result = errors.Join(result, terminateErr)
		}
	}
	return result
}

func processEntries() ([]syscall.ProcessEntry32, error) {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snapshot)
	entry := syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
	if err := syscall.Process32First(snapshot, &entry); err != nil {
		return nil, err
	}
	entries := []syscall.ProcessEntry32{entry}
	for {
		entry = syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(syscall.ProcessEntry32{}))}
		err := syscall.Process32Next(snapshot, &entry)
		if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
}
