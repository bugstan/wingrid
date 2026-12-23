package serve

import "runtime/debug"

// Version is the version of the program: the tag of a release, a pseudo-version of the commit for other builds, "devel" if unknown.
func Version() string {
	info, _ := debug.ReadBuildInfo()
	return versionOf(info)
}

func versionOf(info *debug.BuildInfo) string {
	if info == nil || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "devel"
	}
	return info.Main.Version
}
