//go:build !darwin

package daemon

func platformLeaseProcessStartID(int) *string { return nil }
