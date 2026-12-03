package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaphireLiu/ntfy-notifier/internal/logx"
)

func isolateAppDirs(t *testing.T) {
	t.Helper()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, t.TempDir())
	}
}

func writeManagerConfig(t *testing.T, path, baseURL, topic string) {
	t.Helper()
	body := fmt.Sprintf(`[app]
name = "ntfy test"
app_id = "com.example.ntfytest"
scheme = "ntfy-test"

[server]
base_url = %q
token = "tk_test"

[[topic]]
name = %q
`, baseURL, topic)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func managerStreamServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		topic := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/json")
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintf(w, `{"id":"open-%d","time":%d,"event":"open","topic":%q}`+"\n",
			time.Now().UnixNano(), time.Now().Unix(), topic)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
}

func startManager(t *testing.T, cfgPath, exePath string) *Manager {
	t.Helper()
	mgr, err := NewManager(cfgPath, exePath, logx.Nop())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		mgr.Stop()
	})
	return mgr
}

func TestManagerReloadConfig(t *testing.T) {
	isolateAppDirs(t)
	srv := managerStreamServer(t)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeManagerConfig(t, cfgPath, srv.URL, "one")
	mgr := startManager(t, cfgPath, filepath.Join(dir, "ntfy-notifier.exe"))

	mgr.Pause(time.Hour)
	writeManagerConfig(t, cfgPath, srv.URL, "two")
	if err := mgr.ReloadConfig(); err != nil {
		t.Fatal(err)
	}

	if got := mgr.app().cfg.Topics[0].Name; got != "two" {
		t.Fatalf("topic after reload = %q, want two", got)
	}
	if !mgr.app().Paused() {
		t.Fatal("pause state was not preserved")
	}
	recent := mgr.Recent()
	if len(recent) == 0 || recent[len(recent)-1] != "已重载配置" {
		t.Fatalf("recent events = %v", recent)
	}
}

func TestManagerInvalidConfigKeepsRunningApp(t *testing.T) {
	isolateAppDirs(t)
	srv := managerStreamServer(t)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeManagerConfig(t, cfgPath, srv.URL, "one")
	mgr := startManager(t, cfgPath, filepath.Join(dir, "ntfy-notifier.exe"))
	old := mgr.app()

	if err := os.WriteFile(cfgPath, []byte("[server\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.ReloadConfig(); err == nil {
		t.Fatal("expected invalid config error")
	}
	if mgr.app() != old {
		t.Fatal("invalid config replaced the running app")
	}
	if got := mgr.app().cfg.Topics[0].Name; got != "one" {
		t.Fatalf("topic after rejected reload = %q", got)
	}
}

func TestManagerWatchesConfig(t *testing.T) {
	isolateAppDirs(t)
	srv := managerStreamServer(t)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	writeManagerConfig(t, cfgPath, srv.URL, "one")
	mgr := startManager(t, cfgPath, filepath.Join(dir, "ntfy-notifier.exe"))

	select {
	case <-mgr.watchReady:
	case <-time.After(2 * time.Second):
		t.Fatal("config watcher did not start")
	}

	writeManagerConfig(t, cfgPath, srv.URL, "two")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.app().cfg.Topics[0].Name == "two" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("config file change was not reloaded, topics = %+v", mgr.app().cfg.Topics)
}
