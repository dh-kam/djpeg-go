package djpeg

import "runtime/debug"

// ModulePath is the Go module path of this library.
const ModulePath = "github.com/dh-kam/djpeg-go"

// UpstreamVersion is the IJG libjpeg release whose decompressor this module
// ports and tracks for behavior parity.
const UpstreamVersion = "9f"

// version can be set at link time:
//
//	-ldflags "-X github.com/dh-kam/djpeg-go.version=v0.9.0-202607.1"
var version string

// Version returns the version of this library.
//
// It returns, in order: the link-time version if one was set; the module
// version recorded in the build info when the library is used as a dependency
// of another module (for example "v0.9.0-202607.1"); the main-module version
// when this module itself is the main module; otherwise "devel".
func Version() string {
	if version != "" {
		return version
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "devel"
	}
	for _, dep := range bi.Deps {
		if dep.Path != ModulePath {
			continue
		}
		if dep.Replace != nil && dep.Replace.Version != "" {
			return dep.Replace.Version
		}
		if dep.Version != "" && dep.Version != "(devel)" {
			return dep.Version
		}
		return "devel"
	}
	if bi.Main.Path == ModulePath && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "devel"
}
