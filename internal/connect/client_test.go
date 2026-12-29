package connect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Only valid events reach the app, and scanner reuse cannot overwrite their payload.
func TestParseConnectEvent(t *testing.T) {
	for _, line := range []string{"native SDK log", "PROBE  {}", "PROBE QR", "PROBE QR not-json"} {
		if _, ok := parseEvent([]byte(line)); ok {
			t.Fatalf("accepted %q", line)
		}
	}
	line := []byte(`PROBE HTTP_OBSERVED {"status":"CONNECTED","roomPresent":true,"mainPresent":true,"controllerPresent":true,"nimConnected":true,"command":{"song":"123","playing":true,"progress":987}}`)
	event, ok := parseEvent(line)
	clear(line)
	var snapshot Snapshot
	if !ok || event.Kind != "HTTP_OBSERVED" || json.Unmarshal(event.Data, &snapshot) != nil ||
		!snapshot.Connected() || snapshot.Command == nil || snapshot.Command.Song != "123" ||
		!snapshot.Command.Playing || snapshot.Command.Progress != 987 {
		t.Fatalf("decoded event %q as %+v", event.Data, snapshot)
	}
	snapshot.NIMConnected = false
	if snapshot.Connected() {
		t.Fatal("HTTP room was reported as connected without NIM")
	}
}

// A partial installation must not expose the entry point.
func TestConnectRequiresCompleteRuntime(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("component"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"node.exe", "controller.mjs", "index.js", "package.json",
		"nim-runtime/nimTicketBootstrap.js", "nim-runtime/realtimeTransport.js"} {
		write(name)
	}
	if runtimeReady(dir) {
		t.Fatal("native add-on is missing")
	}
	write("node_modules/node-nim/build/Release/node-nim.node")
	if !runtimeReady(dir) {
		t.Fatal("complete installation was rejected")
	}
}

// The shipped runtime is selected only for Windows x64.
func TestConnectRuntimeLocation(t *testing.T) {
	dir, err := RuntimeDir()
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		if err == nil || Available() {
			t.Fatal("unsupported platform exposed the runtime")
		}
		return
	}
	exe, exeErr := os.Executable()
	if err != nil || exeErr != nil || dir != filepath.Join(filepath.Dir(exe), "connect-runtime") {
		t.Fatalf("runtime dir %q, executable %q, errors %v, %v", dir, exe, err, exeErr)
	}
}
