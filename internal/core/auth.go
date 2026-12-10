package core

// These compile-time assignments keep the cross-module contract explicit without wrappers.
var _ OAuthIntegration = NoOAuth{}
var _ AuthStorageBackend = (*InMemoryAuthStorageBackend)(nil)
