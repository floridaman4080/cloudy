// Cloudy Hub is an independent, headless owner of the NetEase controller.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/nya-owo/cloudy/internal/connect"
	"github.com/nya-owo/cloudy/internal/connecthub"
)

// Use the same Windows credential service as the installed Cloudy. Only the
// hub reads these credentials; desktop network messages do not include them.
type secrets struct{}

func (secrets) Get(key string) ([]byte, error) {
	return mygo.Secrets.Service("io.github.nya-owo.cloud-nya").Get(key)
}
func (secrets) Set(key string, value []byte) error {
	return mygo.Secrets.Service("io.github.nya-owo.cloud-nya").Set(key, value)
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	conf := flag.String("config", filepath.Join(filepath.Dir(exe), "hub-server.json"), "hub configuration file")
	check := flag.Bool("check", false, "check configuration and runtime without signing in")
	flag.Parse()
	b, err := os.ReadFile(*conf)
	if err != nil {
		log.Fatal("无法读取中枢配置：", err)
	}
	var config connecthub.ServerConfig
	if err = json.Unmarshal(b, &config); err != nil {
		log.Fatal("中枢配置格式错误")
	}
	if err = config.Validate(); err != nil {
		log.Fatal(err)
	}
	if !connect.Available() {
		log.Fatal("connect-runtime 运行组件不完整")
	}
	if *check {
		fmt.Println("Cloudy Hub configuration and runtime OK")
		return
	}
	server, err := connecthub.NewServer(config, secrets{}, func(deliver func(connect.Event)) (connecthub.Controller, error) { return connect.Start(deliver) })
	if err != nil {
		log.Fatal(err)
	}
	defer server.Close()
	// Acquire both addresses before restoring the room, so a second hub on
	// the same company computer cannot start another controller process.
	listeners := make([]net.Listener, 0, len(config.Listen))
	for _, address := range config.Listen {
		l, err := net.Listen("tcp", address)
		if err != nil {
			log.Fatal("无法监听中枢地址：", err)
		}
		listeners = append(listeners, l)
	}
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 5 * time.Second}
	defer httpServer.Close()
	failed := make(chan error, len(listeners))
	for _, l := range listeners {
		log.Print("Cloudy Hub 正在监听 ", l.Addr())
		go func(l net.Listener) { failed <- httpServer.Serve(l) }(l)
	}
	server.Restore()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	defer signal.Stop(stop)
	for {
		select {
		case <-tick.C:
			server.Tick()
		case <-stop:
			return
		case <-server.ShutdownRequested():
			return
		case err := <-failed:
			log.Print("中枢服务停止：", err)
			return
		}
	}
}
