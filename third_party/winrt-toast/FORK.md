# Local fork of mtunjic/winrt-toast

Upstream: `github.com/mtunjic/winrt-toast` v1.2.0 (MIT, see `LICENSE`).

This copy adds the pieces ntfy-notifier needs but upstream does not expose:

- `Notification.Tag` and `Notification.Group`
  - set through `IToastNotification2::put_Tag` / `put_Group`
- `Remove(tag, group, appID)`
- `RemoveGroup(group, appID)`
- `Clear(appID)`
- `Notification.IconCrop` emits `hint-crop` on the `appLogoOverride` image
  - `"none"` disables the Windows default circular crop; empty keeps it

The history methods use `IToastNotificationManagerStatics2::History` and
`IToastNotificationHistory`. Tag/Group are not XML attributes: Windows exposes
them as `ToastNotification` properties. `IconCrop` does change the toast XML,
but only adds the standard `hint-crop` attribute.

Keep this directory in sync with upstream when upgrading the dependency.
