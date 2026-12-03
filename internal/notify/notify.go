package notify

import (
	"context"
	"log/slog"
	"sync"

	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
)

// Notifier delivers a notification to the user.
type Notifier interface {
	Notify(ctx context.Context, n model.Notification) error
	// Remove deletes one notification identified by tag and group.
	Remove(tag, group string) error
	// RemoveGroup deletes every notification in a group.
	RemoveGroup(group string) error
	Close() error
}

// Console prints notifications; used for development and non-Windows builds.
type Console struct {
	log *slog.Logger
	mu  sync.Mutex
}

func NewConsole(log *slog.Logger) *Console {
	if log == nil {
		log = slog.Default()
	}
	return &Console{log: log}
}

func (c *Console) Notify(_ context.Context, n model.Notification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.log.Info("toast",
		"title", n.Title,
		"body", n.Body,
		"sound", n.Sound,
		"duration", n.Duration,
		"launch", n.Launch,
		"buttons", len(n.Actions),
		"tag", n.Tag,
		"group", n.Group,
	)
	return nil
}

func (c *Console) Remove(tag, group string) error {
	c.log.Info("toast remove", "tag", tag, "group", group)
	return nil
}

func (c *Console) RemoveGroup(group string) error {
	c.log.Info("toast group remove", "group", group)
	return nil
}

func (c *Console) Close() error { return nil }
