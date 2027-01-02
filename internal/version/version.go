// Package version holds the version of the running Forge.
package version

// Version is the released version, like 0.3.0. The release build sets it from
// the git tag with -ldflags, see .dagger/main.go. Every other build is
// development.
var Version = "development"

// String is the version as it is shown, like v0.3.0, or development.
func String() string {
	if Version == "development" {
		return Version
	}
	return "v" + Version
}

// ReleaseURL is the version's release on GitHub, or empty for development.
func ReleaseURL() string {
	if Version == "development" {
		return ""
	}
	return "https://github.com/kerwood/forge/releases/tag/" + String()
}
