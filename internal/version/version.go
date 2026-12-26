// Package version holds the single product version string shared by the
// binary, the npm and pip wrappers, and the review skill.
//
// Source builds report "dev". Release builds inject the release tag at link
// time:
//
//	-ldflags "-X github.com/Spoonsk/promptreceipts/internal/version.Version=v0.1.0"
package version

// Version is the product version. It is overridden at build time via ldflags.
var Version = "dev"
