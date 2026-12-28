//go:build linux
// +build linux

package info

// machineIDPaths lists the machine ID files in the order they are consulted.
// It is a variable so that tests can inject temporary files
var machineIDPaths = []string{
	"/etc/machine-id",
	"/var/lib/dbus/machine-id",
}
