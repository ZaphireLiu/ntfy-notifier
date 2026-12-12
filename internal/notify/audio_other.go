//go:build !windows

package notify

import "log/slog"

type noopSoundPlayer struct {
	log *slog.Logger
}

// NewSoundPlayer returns a no-op player outside Windows. Alert sounds are a
// Windows-only feature; this keeps the rest of the pipeline testable in WSL.
func NewSoundPlayer(log *slog.Logger) SoundPlayer {
	if log == nil {
		log = slog.Default()
	}
	return &noopSoundPlayer{log: log}
}

func (p *noopSoundPlayer) Play(sound string) error {
	p.log.Debug("alert sound skipped on non-Windows", "sound", sound)
	return nil
}
