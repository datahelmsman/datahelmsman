// Package config owns runtime settings (environment) and the persisted list of
// saved MongoDB connections. A server has no OS keychain, so connection URIs,
// including credentials, live in a file readable only by its owner.
package config
