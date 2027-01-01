package connecthub

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/nya-owo/cloudy/internal/connect"
	"golang.org/x/net/websocket"
)

const frameLimit = 1 << 20

type wireEvent struct {
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
	At   int64           `json:"at"`
}

func event(kind string, data any) wireEvent {
	b, _ := json.Marshal(data)
	return wireEvent{Kind: kind, Data: b, At: time.Now().UnixMilli()}
}

// Client implements the application's existing controller transport. The login
// is remembered for reconnects, but never contains a controller cookie.
type Client struct {
	config  ClientConfig
	deliver func(connect.Event)
	mu      sync.Mutex
	login   map[string]any
	out     chan map[string]any
	ws      *websocket.Conn
	done    chan struct{}
	once    sync.Once
	start   sync.Once
}

func NewClient(config ClientConfig, deliver func(connect.Event)) *Client {
	return &Client{config: config, deliver: deliver, done: make(chan struct{})}
}

func (c *Client) Send(value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var cmd map[string]any
	if err = json.Unmarshal(b, &cmd); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return errors.New("中枢连接已关闭")
	default:
	}
	if cmd["action"] == "login" {
		delete(cmd, "session")
		c.login = cmd
		c.start.Do(func() { go c.run() })
		return nil
	}
	if cmd["action"] == "hub-select" && c.login != nil {
		c.login["hubSync"] = cmd["sync"]
	}
	if c.out == nil {
		return errors.New("中枢暂不可用，等待自动重连")
	}
	select {
	case c.out <- cmd:
		return nil
	default:
		return errors.New("中枢控制繁忙")
	}
}

func (c *Client) Close() {
	c.once.Do(func() { close(c.done) })
	c.mu.Lock()
	ws := c.ws
	c.mu.Unlock()
	if ws != nil {
		_ = ws.Close()
	}
}

func (c *Client) run() {
	for {
		select {
		case <-c.done:
			return
		default:
		}
		c.session()
		select {
		case <-c.done:
			return
		default:
		}
		c.deliver(connect.Event{Kind: "HUB_OFFLINE"})
		select {
		case <-c.done:
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (c *Client) session() {
	u, err := url.Parse(c.config.URL)
	if err != nil {
		return
	}
	config, err := websocket.NewConfig(u.String(), "http://cloudy.local/")
	if err != nil {
		return
	}
	config.Dialer = &net.Dialer{Timeout: 5 * time.Second}
	config.Header = http.Header{"Authorization": {"Bearer " + c.config.Token}, "X-Cloudy-Device": {c.config.Device}}
	ws, err := websocket.DialConfig(config)
	if err != nil {
		return
	}
	ws.MaxPayloadBytes = frameLimit
	defer ws.Close()
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return
	default:
	}
	login := make(map[string]any, len(c.login))
	for k, v := range c.login {
		login[k] = v
	}
	out := make(chan map[string]any, 32)
	c.ws, c.out = ws, out
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.ws, c.out = nil, nil; c.mu.Unlock() }()
	_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if websocket.JSON.Send(ws, login) != nil {
		return
	}
	c.deliver(connect.Event{Kind: "HUB_ONLINE"})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		ping := time.NewTicker(8 * time.Second)
		defer ping.Stop()
		for {
			var cmd map[string]any
			select {
			case <-stop:
				return
			case <-c.done:
				_ = ws.Close()
				return
			case cmd = <-out:
			case <-ping.C:
				cmd = map[string]any{"action": "hub-ping"}
			}
			if at, ok := cmd["observedAt"].(float64); ok {
				cmd["hubAge"] = max(int64(0), time.Now().UnixMilli()-int64(at))
			}
			_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if websocket.JSON.Send(ws, cmd) != nil {
				_ = ws.Close()
				return
			}
		}
	}()
	for {
		_ = ws.SetReadDeadline(time.Now().Add(25 * time.Second))
		var e wireEvent
		if websocket.JSON.Receive(ws, &e) != nil {
			return
		}
		if e.Kind == "HUB_PONG" {
			continue
		}
		c.deliver(rebase(e, time.Now().UnixMilli()))
	}
}

// Translate the company clock to the receiver's clock, preserving the age
// of the authoritative playback position even if the two PCs' clocks differ.
func rebase(e wireEvent, now int64) connect.Event {
	delta := now - e.At
	var v map[string]any
	if e.At > 0 && json.Unmarshal(e.Data, &v) == nil && v != nil {
		adjust := func(m map[string]any, key string) {
			if at, ok := m[key].(float64); ok && at > 0 {
				m[key] = int64(at) + delta
			}
		}
		adjust(v, "receivedAt")
		adjust(v, "observedAt")
		if p, ok := v["command"].(map[string]any); ok {
			adjust(p, "observedAt")
		}
		e.Data, _ = json.Marshal(v)
	}
	return connect.Event{Kind: e.Kind, Data: e.Data}
}
