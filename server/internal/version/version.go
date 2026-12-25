// Package version holds the flowspace server version.
//
// The server version is overridable at build time via
// -ldflags "-X github.com/mirasoth/flowspace/internal/version.Version=x.y.z"
package version

// Name is the service identifier used in /healthz and ACP client info.
const Name = "flowspace"

// Version is the server version. Overridable at build time via ldflags.
var Version = "0.1.10"
