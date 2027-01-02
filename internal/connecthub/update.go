package connecthub

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// requestLocalShutdown is separate from the desktop WebSocket so a software
// update cannot replace the company's active playback-client connection.
func requestLocalShutdown(config ClientConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	u, err := url.Parse(config.URL)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() || config.Device != "company" {
		return errors.New("只能更新本机的公司中枢")
	}
	u.Scheme, u.Path = "http", "/shutdown"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("X-Cloudy-Device", config.Device)
	client := &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("无法停止本机中枢，请检查本机 CloudyHub 版本及运行状态")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return errors.New("本机中枢不接受更新关闭请求")
	}
	return nil
}
