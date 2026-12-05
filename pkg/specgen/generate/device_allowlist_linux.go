//go:build !remote

package generate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.podman.io/podman/v6/pkg/util"

	spec "github.com/opencontainers/runtime-spec/specs-go"
)

// ErrDeviceNotAllowed is returned when a device node is rejected because
// its type and major/minor numbers are not present in the device allowlist.
var ErrDeviceNotAllowed = errors.New("device not allowed by the device allowlist")

// DeviceRule is a single row of the device allowlist table, matching a
// device node by its type ("c" char, "b" block) and major:minor numbers.
type DeviceRule struct {
	Type  string
	Major int64
	Minor int64
	Allow bool
}

// deviceKey is the lookup key of the allowlist table: type + major + minor.
type deviceKey struct {
	devType string
	major   int64
	minor   int64
}

// DeviceAllowList is the device-type-major/minor-allow table consulted
// before a device node is added (mounted) into a container. Lookups are
// O(1) map accesses so large numbers of devices can be vetted quickly.
type DeviceAllowList struct {
	rules map[deviceKey]bool
}

// NewDeviceAllowList builds the lookup table from the given rules. A nil
// or empty rule set yields an empty table that denies every device.
func NewDeviceAllowList(rules []DeviceRule) *DeviceAllowList {
	l := &DeviceAllowList{rules: make(map[deviceKey]bool, len(rules))}
	for _, r := range rules {
		l.rules[deviceKey{r.Type, r.Major, r.Minor}] = r.Allow
	}
	return l
}

// Allows reports whether a device node with the given type and major/minor
// numbers may be passed into a container. A nil or empty table denies
// everything.
func (l *DeviceAllowList) Allows(devType string, major, minor int64) bool {
	if l == nil {
		return false
	}
	allow, ok := l.rules[deviceKey{devType, major, minor}]
	return ok && allow
}

// Validate checks a resolved device against the table, returning a
// descriptive error wrapping ErrDeviceNotAllowed when it is rejected.
func (l *DeviceAllowList) Validate(dev *spec.LinuxDevice) error {
	if l.Allows(dev.Type, dev.Major, dev.Minor) {
		return nil
	}
	return fmt.Errorf("device %s (type %s, major:minor %d:%d): %w",
		dev.Path, dev.Type, dev.Major, dev.Minor, ErrDeviceNotAllowed)
}

// ValidateDevicePath resolves path (following symlinks), stats the device
// node, and vets its type and major/minor numbers against the table. If
// the node disappears concurrently the stat error is returned, so a
// deleted device is never allowed through.
func (l *DeviceAllowList) ValidateDevicePath(path string) error {
	dev, err := deviceFromResolvedPath(path)
	if err != nil {
		return err
	}
	return l.Validate(dev)
}

// deviceFromResolvedPath returns the device information for path,
// resolving symlinks first so the real node's type and major/minor
// numbers are inspected rather than the link itself.
func deviceFromResolvedPath(path string) (*spec.LinuxDevice, error) {
	resolved := path
	if fi, err := os.Lstat(path); err != nil {
		return nil, err
	} else if fi.Mode()&os.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		resolved = target
	}
	dev, err := util.DeviceFromPath(resolved)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid device: %w", path, err)
	}
	dev.Path = path
	return dev, nil
}

// defaultDeviceAllowList is the built-in device-type-major/minor-allow
// table: the well-known safe character devices. Anything else (notably
// block devices such as host disks) is rejected before mount.
var defaultDeviceAllowList = NewDeviceAllowList([]DeviceRule{
	{Type: "c", Major: 1, Minor: 3, Allow: true},    // /dev/null
	{Type: "c", Major: 1, Minor: 5, Allow: true},    // /dev/zero
	{Type: "c", Major: 1, Minor: 7, Allow: true},    // /dev/full
	{Type: "c", Major: 1, Minor: 8, Allow: true},    // /dev/random
	{Type: "c", Major: 1, Minor: 9, Allow: true},    // /dev/urandom
	{Type: "c", Major: 5, Minor: 0, Allow: true},    // /dev/tty
	{Type: "c", Major: 5, Minor: 1, Allow: true},    // /dev/console
	{Type: "c", Major: 5, Minor: 2, Allow: true},    // /dev/ptmx
	{Type: "c", Major: 10, Minor: 200, Allow: true}, // /dev/net/tun
	{Type: "c", Major: 10, Minor: 229, Allow: true}, // /dev/fuse
})
