// Package connect runs the independently authenticated Windows NIM controller.
package connect

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

type Event struct {
	Kind string
	Data json.RawMessage
}

type Playback struct {
	Song       string `json:"song"`
	Former     string `json:"former"`
	Playing    bool   `json:"playing"`
	Progress   int64  `json:"progress"`
	Type       string `json:"type"`
	Actor      string `json:"actor"`
	ClientSeq  int64  `json:"clientSeq"`
	ServerSeq  int64  `json:"serverSeq"`
	ObservedAt int64  `json:"observedAt"`
}

type Snapshot struct {
	HubShared                bool      `json:"hubShared,omitempty"`
	HubPhoneConnected        bool      `json:"hubPhoneConnected,omitempty"`
	HubPhoneRoom             bool      `json:"hubPhoneRoom,omitempty"`
	RoomID                   string    `json:"roomId"`
	Status                   string    `json:"status"`
	RoomPresent              bool      `json:"roomPresent"`
	MemberCount              int       `json:"memberCount"`
	MainPresent              bool      `json:"mainPresent"`
	ControllerPresent        bool      `json:"controllerPresent"`
	NIMConnected             bool      `json:"nimConnected"`
	Command                  *Playback `json:"command"`
	Queue                    []string  `json:"queue"`
	Random                   []string  `json:"random"`
	Mode                     string    `json:"mode"`
	ListMode                 string    `json:"listMode"`
	FMOwner                  string    `json:"fmOwner"`
	ControllerVersion        int64     `json:"controllerVersion"`
	ControllerVersionPending bool      `json:"controllerVersionPending"`
}

func (s Snapshot) Connected() bool {
	if s.HubShared {
		return s.RoomPresent && s.Command != nil
	}
	return s.NIMConnected && s.RoomPresent && s.MainPresent && s.ControllerPresent && s.Status == "CONNECTED"
}

func (s Snapshot) NativeFM() bool { return s.ListMode == "FM" && s.FMOwner == "phone-main" }

type Client struct {
	cmd  *exec.Cmd
	send chan []byte
	done chan struct{}
}

func RuntimeDir() (string, error) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return "", errors.New("跨设备控制试用版目前支持 Windows x64")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "connect-runtime"), nil
}

var available = sync.OnceValue(func() bool {
	dir, err := RuntimeDir()
	return err == nil && runtimeReady(dir)
})

func Available() bool { return available() }

func runtimeReady(dir string) bool {
	for _, file := range []string{
		"node.exe", "controller.mjs", "index.js", "package.json",
		"nim-runtime/nimTicketBootstrap.js", "nim-runtime/realtimeTransport.js",
		"node_modules/node-nim/build/Release/node-nim.node",
	} {
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

func parseEvent(line []byte) (Event, bool) {
	payload, ok := bytes.CutPrefix(line, []byte("PROBE "))
	if !ok {
		return Event{}, false
	}
	kind, data, ok := bytes.Cut(payload, []byte(" "))
	if !ok || len(kind) == 0 || !json.Valid(data) {
		return Event{}, false
	}
	return Event{Kind: string(kind), Data: bytes.Clone(data)}, true
}

// Start reads only our structured event lines. Native SDK diagnostic output
// stays out of Cloudy's logs, including the private controller login session.
func Start(deliver func(Event)) (*Client, error) {
	dir, err := RuntimeDir()
	if err != nil {
		return nil, err
	}
	if !runtimeReady(dir) {
		return nil, errors.New("跨设备运行组件不完整")
	}
	cmd := exec.Command(filepath.Join(dir, "node.exe"), filepath.Join(dir, "controller.mjs"))
	cmd.Dir = dir
	hide(cmd)
	cmd.Stderr = io.Discard
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	c := &Client{cmd: cmd, send: make(chan []byte, 32), done: make(chan struct{})}
	go func() {
		defer in.Close()
		for {
			select {
			case <-c.done:
				return
			case data := <-c.send:
				if _, err := in.Write(append(data, '\n')); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 8192), 2<<20)
		for scanner.Scan() {
			if event, ok := parseEvent(scanner.Bytes()); ok {
				deliver(event)
			}
		}
		if scanner.Err() != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		close(c.done)
		deliver(Event{Kind: "EXIT"})
	}()
	return c, nil
}

func (c *Client) Send(command any) error {
	data, err := json.Marshal(command)
	if err != nil {
		return err
	}
	select {
	case <-c.done:
		return errors.New("跨设备控制进程已退出")
	default:
	}
	select {
	case c.send <- data:
		return nil
	case <-c.done:
		return errors.New("跨设备控制进程已退出")
	default:
		return errors.New("跨设备控制繁忙")
	}
}

// Close is bounded even if native SDK shutdown blocks.
func (c *Client) Close() {
	_ = c.Send(map[string]any{"action": "stop", "end": false})
	select {
	case <-c.done:
	case <-time.After(4 * time.Second):
		_ = c.cmd.Process.Kill()
	}
}
