package core

// The Rust auth::mod.rs re-export surface is represented by package-level declarations in Go.
// These compile-time assignments keep the cross-module contract explicit without wrappers.
var _ OAuthIntegration = NoOAuth{}
var _ AuthStorageBackend = (*InMemoryAuthStorageBackend)(nil)
