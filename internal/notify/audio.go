package notify

// SoundPlayer plays an alert sound independently of the Windows toast pipeline.
// The toast audio is subject to Focus Assist / Do Not Disturb; a sound played
// by the app itself is not, which is what makes the per-topic alert sound keep
// working while notifications are silenced.
type SoundPlayer interface {
	// Play starts sound asynchronously. A new Play stops the previous sound.
	// Names are resolved by the platform implementation; an absolute .wav path
	// is always accepted on Windows.
	Play(sound string) error
}
