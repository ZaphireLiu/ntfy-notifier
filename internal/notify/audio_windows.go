//go:build windows

package notify

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	sndAsync     = 0x0001
	sndNoDefault = 0x0002
	sndFilename  = 0x00020000
)

var procPlaySoundW = windows.NewLazySystemDLL("winmm.dll").NewProc("PlaySoundW")

type windowsSoundPlayer struct {
	log *slog.Logger
}

// NewSoundPlayer returns a player backed by winmm.dll's PlaySound. Only WAV
// files are supported by that API.
func NewSoundPlayer(log *slog.Logger) SoundPlayer {
	if log == nil {
		log = slog.Default()
	}
	return &windowsSoundPlayer{log: log}
}

func (p *windowsSoundPlayer) Play(sound string) error {
	path, err := resolveSoundPath(sound)
	if err != nil {
		return err
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	ok, _, callErr := procPlaySoundW.Call(
		uintptr(unsafe.Pointer(ptr)),
		0,
		sndFilename|sndAsync|sndNoDefault,
	)
	if ok == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return fmt.Errorf("PlaySound %q: %w", path, callErr)
		}
		return fmt.Errorf("PlaySound %q failed", path)
	}
	p.log.Debug("alert sound played", "sound", path)
	return nil
}

// soundFiles maps the config-facing names to the WAV files shipped with
// Windows. The filenames are stable across Windows 10/11 locales.
var soundFiles = func() map[string]string {
	m := map[string]string{
		"default":      "Windows Notify System Generic.wav",
		"notification": "Windows Notify System Generic.wav",
		"mail":         "Windows Notify Email.wav",
		"email":        "Windows Notify Email.wav",
		"reminder":     "Windows Notify Calendar.wav",
		"calendar":     "Windows Notify Calendar.wav",
		"sms":          "Windows Notify Messaging.wav",
		"message":      "Windows Notify Messaging.wav",
		"alarm":        "Alarm01.wav",
	}
	for i := 1; i <= 10; i++ {
		m[fmt.Sprintf("alarm%d", i)] = fmt.Sprintf("Alarm%02d.wav", i)
	}
	return m
}()

func resolveSoundPath(sound string) (string, error) {
	sound = strings.TrimSpace(sound)
	if sound == "" {
		return "", fmt.Errorf("alert sound is empty")
	}
	if name, ok := soundFiles[strings.ToLower(sound)]; ok {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		path := filepath.Join(root, "Media", name)
		if err := checkSoundFile(path); err != nil {
			return "", err
		}
		return path, nil
	}
	if !filepath.IsAbs(sound) {
		return "", fmt.Errorf("alert sound %q is neither a known name nor an absolute path", sound)
	}
	if !strings.EqualFold(filepath.Ext(sound), ".wav") {
		return "", fmt.Errorf("alert sound %q must be a .wav file", sound)
	}
	if err := checkSoundFile(sound); err != nil {
		return "", err
	}
	return sound, nil
}

func checkSoundFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("alert sound %q: %w", path, err)
	}
	if st.IsDir() {
		return fmt.Errorf("alert sound %q is a directory", path)
	}
	return nil
}
