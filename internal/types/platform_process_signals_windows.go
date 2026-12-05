//go:build windows

package types

import "errors"

func StopOwnProcessGroup() error {
	return errors.New("stopping a Unix process group is unavailable on Windows")
}
func IgnoreSigintForSuspend() error {
	return errors.New("Unix SIGINT handling is unavailable on Windows")
}
func RestoreDefaultSigint() error {
	return errors.New("Unix SIGINT handling is unavailable on Windows")
}
