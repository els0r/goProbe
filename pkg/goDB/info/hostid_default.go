//go:build !linux
// +build !linux

package info

// machineIDPaths lists the machine ID files in the order they are consulted. There are
// none on this platform, so host.id is the only source.
// It is a variable so that tests can inject temporary files
var machineIDPaths []string
