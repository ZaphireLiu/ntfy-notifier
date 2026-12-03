package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/ZaphireLiu/ntfy-notifier/internal/action"
	"github.com/ZaphireLiu/ntfy-notifier/internal/activate"
	"github.com/ZaphireLiu/ntfy-notifier/internal/app"
	"github.com/ZaphireLiu/ntfy-notifier/internal/autostart"
	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/logx"
	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
	"github.com/ZaphireLiu/ntfy-notifier/internal/notify"
	"github.com/ZaphireLiu/ntfy-notifier/internal/paths"
	"github.com/ZaphireLiu/ntfy-notifier/internal/singleinstance"
	"github.com/ZaphireLiu/ntfy-notifier/internal/tray"
)

var version = "dev"

//go:embed icon.ico
var trayIcon []byte

func main() {
	cfgPath := flag.String("config", paths.DefaultConfigPath(), "path to config.toml")
	console := flag.Bool("console", false, "also log to stderr")
	debug := flag.Bool("debug", false, "enable debug logging")
	testToast := flag.Bool("test-toast", false, "send a test toast and exit")
	testMessage := flag.String("test-message", "", "process one message from a JSON file and exit")
	activateURI := flag.String("activate", "", "handle a toast activation URI (internal)")
	unregister := flag.Bool("unregister", false, "remove URI scheme and autostart entries")
	showVersion := flag.Bool("version", false, "print version and exit")
	autostartFlag := flag.Bool("autostart", false, "set when started at login (internal)")
	flag.Parse()
	_ = autostartFlag

	if *showVersion {
		fmt.Printf("ntfy-notifier %s\n", version)
		return
	}

	log, closeLog := logx.New(paths.LogFile(), *debug, *console)
	defer closeLog()
	slog.SetDefault(log)

	exePath, err := os.Executable()
	if err != nil {
		log.Error("cannot determine executable path", "err", err)
		os.Exit(1)
	}

	if *unregister {
		runUnregister(*cfgPath, exePath, log)
		return
	}
	if *activateURI != "" {
		runActivate(*activateURI, *cfgPath, log)
		return
	}

	if *testToast || *testMessage != "" {
		// One-shot commands must work while the tray instance is running.
		// NewForTest gives them a read-only view of state.json so they cannot
		// clobber the owner's cursor or script KV.
		a, err := app.NewForTest(*cfgPath, log)
		if err != nil {
			log.Error("startup failed", "err", err)
			os.Exit(1)
		}
		registerScheme(a, exePath, log)
		var runErr error
		if *testToast {
			runErr = a.TestToast()
		} else {
			runErr = runTestMessage(a, *testMessage)
		}
		a.Stop()
		if runErr != nil {
			log.Error("test failed", "err", runErr)
			os.Exit(1)
		}
		return
	}

	lock, already, err := singleinstance.Acquire(`Local\ntfy-notifier`)
	if err != nil {
		log.Warn("single instance check failed", "err", err)
	} else if already {
		log.Info("another instance is already running")
		return
	}
	if lock != nil {
		defer lock.Release()
	}

	mgr, err := app.NewManager(*cfgPath, exePath, log)
	if err != nil {
		log.Error("startup failed", "err", err)
		os.Exit(1)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := mgr.Start(ctx); err != nil {
		log.Error("start failed", "err", err)
		os.Exit(1)
	}

	tray.Run(ctx, mgr, tray.Actions{
		Pause:        mgr.Pause,
		Resume:       mgr.Resume,
		Reload:       mgr.ReloadScripts,
		ReloadConfig: func() { _ = mgr.ReloadConfig() },
		OpenConfig:   func() { openPath(mgr.ConfigDir(), log) },
		OpenScripts:  func() { openPath(mgr.ScriptDir(), log) },
		OpenLogs:     func() { openPath(mgr.LogDir(), log) },
		Autostart:    autostart.Enabled(exePath),
		SetAutostart: func(v bool) error { return autostart.Set(v, exePath) },
		Quit:         cancel,
	}, trayIcon)

	cancel()
	mgr.Stop()
	log.Info("stopped")
}

func registerScheme(a *app.App, exePath string, log *slog.Logger) {
	if err := activate.RegisterScheme(a.Scheme(), exePath); err != nil {
		log.Warn("could not register URI scheme; toast click actions will not work", "err", err)
	}
}

func runUnregister(cfgPath, exePath string, log *slog.Logger) {
	scheme := "ntfy-notifier"
	appID := "com.example.ntfynotifier"
	if cfg, err := config.Load(cfgPath); err == nil {
		scheme = cfg.App.Scheme
		appID = cfg.App.AppID
	}
	if err := notify.Unregister(appID); err != nil {
		log.Warn("unregister app id failed", "err", err)
	}
	if err := activate.UnregisterScheme(scheme); err != nil {
		log.Warn("unregister scheme failed", "err", err)
	}
	if err := autostart.Set(false, exePath); err != nil {
		log.Warn("disable autostart failed", "err", err)
	}
	log.Info("unregistered", "scheme", scheme)
}

func runActivate(raw, cfgPath string, log *slog.Logger) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Error("activation failed: config", "err", err)
		return
	}
	pending, err := activate.NewPending(paths.PendingDir(), cfg.Actions.PendingTTL.Std(), log)
	if err != nil {
		log.Error("activation failed: pending", "err", err)
		return
	}
	ex := action.New(cfg.Actions, log)
	if err := activate.Handle(context.Background(), raw, cfg.App.Scheme, pending, ex, log); err != nil {
		log.Warn("activation failed", "err", err)
	}
}

func runTestMessage(a *app.App, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m model.Message
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.Event == "" {
		m.Event = model.EventMessage
	}
	if m.Topic == "" {
		return fmt.Errorf("message has no topic")
	}
	if m.Priority <= 0 {
		m.Priority = 3
	}
	a.HandleMessage(m)
	return nil
}

func openPath(path string, log *slog.Logger) {
	if path == "" {
		return
	}
	if err := action.OpenPath(path); err != nil {
		log.Warn("open path failed", "path", path, "err", err)
	}
}
