package connecthub

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ClientConfig is installed beside Cloudy.exe on each computer. The token
// authenticates only this device to the hub; it is never a NetEase credential.
type ClientConfig struct {
	URL    string `json:"url"`
	Device string `json:"device"`
	Token  string `json:"token"`
}

type Device struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

type ServerConfig struct {
	Listen  []string `json:"listen"`
	Devices []Device `json:"devices"`
}

type DeviceStatus struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Sync   bool   `json:"sync"`
}

var tailscale = netip.MustParsePrefix("100.64.0.0/10")

func privateAddress(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsLoopback() || tailscale.Contains(ip))
}

func (c ClientConfig) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "ws" || !privateAddress(u.Hostname()) || u.Port() == "" || u.Path != "/connect" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("中枢地址须为本机或 Tailscale IPv4 的 ws://地址:端口/connect")
	}
	if c.Device == "" || len(c.Token) < 43 {
		return errors.New("中枢设备配对信息不完整")
	}
	return nil
}

func (c ServerConfig) Validate() error {
	if len(c.Listen) == 0 || len(c.Devices) == 0 {
		return errors.New("中枢需要监听地址和至少一台配对设备")
	}
	for _, address := range c.Listen {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port == "" || !privateAddress(host) {
			return errors.New("中枢仅监听本机或 Tailscale IPv4 地址")
		}
	}
	ids, tokens := map[string]bool{}, map[string]bool{}
	for _, device := range c.Devices {
		if strings.TrimSpace(device.ID) == "" || strings.TrimSpace(device.Name) == "" || len(device.Token) < 43 || ids[device.ID] || tokens[device.Token] {
			return errors.New("设备名称、ID 和独立配对令牌必须有效")
		}
		ids[device.ID], tokens[device.Token] = true, true
	}
	return nil
}

// The presence of an invalid file is also significant: an opted-in computer
// must never fall back to a second local controller because of a typo.
var LocalConfig = sync.OnceValues(func() (*ClientConfig, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "cloudy-hub.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var c ClientConfig
	if err != nil {
		return &c, err
	}
	if err = json.Unmarshal(b, &c); err == nil {
		err = c.Validate()
	}
	return &c, err
})
