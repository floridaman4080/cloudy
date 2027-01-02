//go:build windows

package connecthub

import (
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Find only the hub executable in the installation being updated, not a
// different copy running beside it. Keep a process handle until it has exited.
func localHubProcess(exe string) (windows.Handle, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "CloudyHub.exe") {
			continue
		}
		process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, entry.ProcessID)
		if err != nil {
			if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				continue
			}
			return 0, errors.New("无法检查运行中的 CloudyHub")
		}
		buf := make([]uint16, 32768)
		size := uint32(len(buf))
		err = windows.QueryFullProcessImageName(process, 0, &buf[0], &size)
		if err == nil && strings.EqualFold(filepath.Clean(windows.UTF16ToString(buf[:size])), filepath.Clean(exe)) {
			return process, nil
		}
		windows.CloseHandle(process)
		if err != nil {
			return 0, errors.New("无法确认 CloudyHub 的安装位置")
		}
	}
	if err != nil && !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return 0, err
	}
	return 0, nil
}

// PauseLocalHubForUpdate is called after downloading an update, before MyGo
// swaps the program files. A previously running hub is resumed after success
// or failure. A home computer never stops the remote company hub.
func PauseLocalHubForUpdate() (resume func() error, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(exe)
	if real, e := filepath.EvalSymlinks(dir); e == nil {
		dir = real
	}
	if _, err = os.Stat(filepath.Join(dir, "hub-server.json")); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "CloudyHub.exe")
	process, err := localHubProcess(path)
	if err != nil {
		return nil, err
	}
	if process == 0 {
		return nil, nil
	}
	defer windows.CloseHandle(process)
	config, err := LocalConfig()
	if err != nil || config == nil {
		return nil, errors.New("公司电脑中枢配对文件无效，无法自动更新中枢")
	}
	if err = requestLocalShutdown(*config); err != nil {
		return nil, err
	}
	resume = func() error { return resumeLocalHub(path, *config) }
	status, err := windows.WaitForSingleObject(process, 12000)
	if err != nil || status != windows.WAIT_OBJECT_0 {
		return resume, errors.New("等待本机 CloudyHub 退出超时，更新已暂停")
	}
	return resume, nil
}

func resumeLocalHub(path string, config ClientConfig) error {
	// A shutdown timeout may have left the original hub running.
	process, err := localHubProcess(path)
	if err != nil {
		return err
	}
	if process != 0 {
		windows.CloseHandle(process)
		return nil
	}
	dir := filepath.Dir(path)
	logDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "CloudyHub")
	if err = os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	stdout, err := os.OpenFile(filepath.Join(logDir, "stdout.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(filepath.Join(logDir, "stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer stderr.Close()
	cmd := exec.Command(path, "-config", filepath.Join(dir, "hub-server.json"))
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err = cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	address, err := url.Parse(config.URL)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return errors.New("CloudyHub 启动后退出，请检查中枢日志")
		default:
		}
		conn, err := net.DialTimeout("tcp", address.Host, 250*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("CloudyHub 启动后暂未监听，请检查网络并运行 Start-Hub.cmd")
}
