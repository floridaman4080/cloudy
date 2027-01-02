//go:build !windows

package connecthub

// Hub playback is currently available on Windows only.
func PauseLocalHubForUpdate() (resume func() error, err error) { return nil, nil }
