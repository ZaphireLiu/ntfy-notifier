module github.com/ZaphireLiu/ntfy-notifier

go 1.26.0

require (
	fyne.io/systray v1.12.2
	github.com/BurntSushi/toml v1.6.0
	github.com/fsnotify/fsnotify v1.10.1
	github.com/mtunjic/winrt-toast v1.2.0
	github.com/yuin/gopher-lua v1.1.2
	golang.org/x/sys v0.50.0
	gopkg.in/natefinch/lumberjack.v2 v2.2.1
)

require github.com/godbus/dbus/v5 v5.1.0 // indirect

replace github.com/mtunjic/winrt-toast => ./third_party/winrt-toast
