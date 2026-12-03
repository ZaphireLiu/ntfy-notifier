# Local fork of mtunjic/winrt-toast

Upstream: `github.com/mtunjic/winrt-toast` v1.2.0 (MIT, see `LICENSE`).

This copy adds the pieces ntfy-notifier needs but upstream does not expose:

- `Notification.Tag` and `Notification.Group`
  - set through `IToastNotification2::put_Tag` / `put_Group`
- `Remove(tag, group, appID)`
- `RemoveGroup(group, appID)`
- `Clear(appID)`

The history methods use `IToastNotificationManagerStatics2::History` and
`IToastNotificationHistory`. No XML schema changes are involved: Windows
exposes Tag/Group as `ToastNotification` properties, not toast XML attributes.

Keep this directory in sync with upstream when upgrading the dependency.
