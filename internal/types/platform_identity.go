package types

// SocketIdentityAt returns the device and inode of the endpoint path, or nil when
// the platform does not expose a filesystem identity for it.
func SocketIdentityAt(path string) *SocketIdentity { return socketIdentityAt(path) }
