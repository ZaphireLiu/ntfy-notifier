package app

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/ZaphireLiu/ntfy-notifier/internal/activate"
	"github.com/ZaphireLiu/ntfy-notifier/internal/autostart"
	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/notify"
)

// Manager owns the live App and rebuilds it when config.toml changes.
type Manager struct {
	mu      sync.RWMutex
	current *App

	cfgPath string
	exePath string
	log     *slog.Logger
	ctx     context.Context

	reloadMu   sync.Mutex
	watchReady chan struct{}
}

// NewManager creates an App from cfgPath but does not start it yet.
func NewManager(cfgPath, exePath string, log *slog.Logger) (*Manager, error) {
	if log == nil {
		log = slog.Default()
	}
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("config path: %w", err)
	}
	a, err := New(abs, log)
	if err != nil {
		return nil, err
	}
	return &Manager{
		current:    a,
		cfgPath:    abs,
		exePath:    exePath,
		log:        log,
		watchReady: make(chan struct{}),
	}, nil
}

// Start starts the current App and the config watcher.
func (m *Manager) Start(ctx context.Context) error {
	m.ctx = ctx
	m.applySystemIntegration(m.app())
	if err := m.app().Start(ctx); err != nil {
		return err
	}
	go m.watchConfig(ctx)
	return nil
}

// Stop stops the current App. Cancel the context passed to Start first so the
// config watcher exits too.
func (m *Manager) Stop() {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.app().Stop()
}

// ReloadConfig validates the file, stops the old App, and starts a fresh one.
// If validation fails the old App keeps running. If starting the new App fails
// the old one is already stopped, but the tray stays alive and another reload
// can be triggered after fixing the problem.
func (m *Manager) ReloadConfig() error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()

	if m.ctx == nil || m.ctx.Err() != nil {
		return fmt.Errorf("config reload: shutting down")
	}
	if _, err := config.Load(m.cfgPath); err != nil {
		m.log.Error("config reload rejected", "err", err)
		m.app().addRecent("配置重载失败")
		return err
	}

	old := m.app()
	pausedUntil := old.pausedUntil.Load()
	recent := old.Recent()
	oldScheme := old.cfg.App.Scheme
	oldAppID := old.cfg.App.AppID

	// Stop the old instance before opening state.json again so two stores never
	// write the same file.
	old.Stop()

	newApp, err := New(m.cfgPath, m.log)
	if err != nil {
		m.log.Error("config reload failed", "err", err)
		old.addRecent("配置重载失败")
		return err
	}
	newApp.pausedUntil.Store(pausedUntil)
	newApp.recentMu.Lock()
	newApp.recent = append([]string(nil), recent...)
	newApp.recentMu.Unlock()

	if oldScheme != newApp.cfg.App.Scheme {
		if err := activate.UnregisterScheme(oldScheme); err != nil {
			m.log.Warn("could not unregister old URI scheme", "scheme", oldScheme, "err", err)
		}
	}
	if oldAppID != newApp.cfg.App.AppID {
		if err := notify.Unregister(oldAppID); err != nil {
			m.log.Warn("could not unregister old app ID", "app_id", oldAppID, "err", err)
		}
	}
	m.applySystemIntegration(newApp)

	if err := newApp.Start(m.ctx); err != nil {
		newApp.Stop()
		m.log.Error("config reload start failed", "err", err)
		old.addRecent("配置重载失败")
		return err
	}

	m.mu.Lock()
	m.current = newApp
	m.mu.Unlock()
	newApp.addRecent("已重载配置")
	m.log.Info("config reloaded", "topics", len(newApp.cfg.EnabledTopics()))
	return nil
}

// watchConfig watches the config directory so editor atomic saves (rename)
// still trigger a reload. Events are filtered to the exact config path.
func (m *Manager) watchConfig(ctx context.Context) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		m.log.Warn("config watcher disabled", "err", err)
		m.markWatchReady()
		return
	}
	defer w.Close()

	dir := filepath.Dir(m.cfgPath)
	if err := w.Add(dir); err != nil {
		m.log.Warn("config watcher disabled", "dir", dir, "err", err)
		m.markWatchReady()
		return
	}
	m.markWatchReady()

	var timer *time.Timer
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			m.log.Warn("config watcher error", "err", err)
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			if filepath.Clean(ev.Name) != m.cfgPath {
				continue
			}
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(300*time.Millisecond, func() {
				select {
				case <-ctx.Done():
					return
				default:
				}
				if err := m.ReloadConfig(); err != nil {
					m.log.Error("config reload failed", "err", err)
				}
			})
		}
	}
}

func (m *Manager) applySystemIntegration(a *App) {
	if err := activate.RegisterScheme(a.Scheme(), m.exePath); err != nil {
		m.log.Warn("could not register URI scheme; toast click actions will not work", "err", err)
	}
	if a.AutostartEnabled() || autostart.Enabled(m.exePath) {
		// Refresh the command line so a moved executable keeps working, even
		// when autostart was toggled from the tray rather than the config.
		if err := autostart.Set(true, m.exePath); err != nil {
			m.log.Warn("could not enable autostart", "err", err)
		}
	}
}

func (m *Manager) markWatchReady() {
	select {
	case <-m.watchReady:
	default:
		close(m.watchReady)
	}
}

func (m *Manager) app() *App {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// The methods below keep the tray Provider and Actions APIs stable while the
// underlying App is swapped.

func (m *Manager) Pause(d time.Duration) { m.app().Pause(d) }
func (m *Manager) Resume()               { m.app().Resume() }
func (m *Manager) ReloadScripts()        { m.app().ReloadScripts() }
func (m *Manager) StatusText() string    { return m.app().StatusText() }
func (m *Manager) StatusDetail() string  { return m.app().StatusDetail() }
func (m *Manager) Recent() []string      { return m.app().Recent() }
func (m *Manager) ConfigPath() string    { return m.app().ConfigPath() }
func (m *Manager) ConfigDir() string     { return m.app().ConfigDir() }
func (m *Manager) ScriptDir() string     { return m.app().ScriptDir() }
func (m *Manager) LogDir() string        { return m.app().LogDir() }
func (m *Manager) Scheme() string        { return m.app().Scheme() }
func (m *Manager) AutostartEnabled() bool {
	return m.app().AutostartEnabled()
}
