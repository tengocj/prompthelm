// Package buildinfo holds public version metadata. Version can be overridden
// at build time with -ldflags "-X .../buildinfo.Version=x.y.z".
package buildinfo

// Version is the public PromptHelm version.
var Version = "0.1.0"
