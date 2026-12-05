//go:build !remote

package generate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Same device type with different major/minor numbers must not match.
func TestDeviceAllowListSameTypeDifferentNumbers(t *testing.T) {
	list := NewDeviceAllowList([]DeviceRule{
		{Type: "c", Major: 1, Minor: 3, Allow: true},  // /dev/null
		{Type: "b", Major: 8, Minor: 0, Allow: false}, // explicit deny
	})

	assert.True(t, list.Allows("c", 1, 3), "exact table hit must be allowed")
	assert.False(t, list.Allows("c", 1, 4), "same type+major, different minor must be denied")
	assert.False(t, list.Allows("c", 2, 3), "same type+minor, different major must be denied")
	assert.False(t, list.Allows("b", 1, 3), "same numbers, different type must be denied")
	assert.False(t, list.Allows("b", 8, 0), "explicit deny rule must be denied")
}

// An empty allowlist denies every device, including /dev/null.
func TestDeviceAllowListEmpty(t *testing.T) {
	for _, list := range []*DeviceAllowList{NewDeviceAllowList(nil), NewDeviceAllowList([]DeviceRule{}), nil} {
		assert.False(t, list.Allows("c", 1, 3))
		err := list.ValidateDevicePath("/dev/null")
		require.ErrorIs(t, err, ErrDeviceNotAllowed)
	}
}

// A device given through a symlink must be validated by the resolved
// target's type and major/minor numbers.
func TestDeviceAllowListSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "null-link")
	require.NoError(t, os.Symlink("/dev/null", link))

	require.NoError(t, defaultDeviceAllowList.ValidateDevicePath(link),
		"symlink to allowlisted /dev/null must pass")

	// A symlink does not smuggle a non-device (or non-listed) node through.
	regular := filepath.Join(dir, "regular")
	require.NoError(t, os.WriteFile(regular, []byte("x"), 0o644))
	regularLink := filepath.Join(dir, "regular-link")
	require.NoError(t, os.Symlink(regular, regularLink))
	require.Error(t, defaultDeviceAllowList.ValidateDevicePath(regularLink),
		"symlink to a regular file must be rejected")

	empty := NewDeviceAllowList(nil)
	require.ErrorIs(t, empty.ValidateDevicePath(link), ErrDeviceNotAllowed,
		"symlink to /dev/null must still be denied by an empty allowlist")
}

// A device node deleted concurrently must never be allowed: validation
// either succeeds while the node exists or fails with fs.ErrNotExist.
func TestDeviceAllowListConcurrentDelete(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "flapping-link")
	require.NoError(t, os.Symlink("/dev/null", link))

	// Deterministic: after deletion the lookup fails with ErrNotExist.
	require.NoError(t, defaultDeviceAllowList.ValidateDevicePath(link))
	require.NoError(t, os.Remove(link))
	err := defaultDeviceAllowList.ValidateDevicePath(link)
	require.Error(t, err)
	require.True(t, errors.Is(err, fs.ErrNotExist), "deleted device must surface ErrNotExist, got %v", err)

	// Concurrent: hammer validation while another goroutine deletes and
	// recreates the node; the only acceptable outcomes are success or
	// fs.ErrNotExist.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Remove(link)
			_ = os.Symlink("/dev/null", link)
		}
	}()
	for i := 0; i < 1000; i++ {
		err := defaultDeviceAllowList.ValidateDevicePath(link)
		if err != nil {
			require.True(t, errors.Is(err, fs.ErrNotExist),
				"concurrent delete must yield ErrNotExist, got %v", err)
		}
	}
	close(stop)
	wg.Wait()
}

// Default table: well-known safe char devices pass, host disks do not.
func TestDefaultDeviceAllowList(t *testing.T) {
	require.NoError(t, defaultDeviceAllowList.ValidateDevicePath("/dev/null"))
	require.NoError(t, defaultDeviceAllowList.ValidateDevicePath("/dev/zero"))
	require.NoError(t, defaultDeviceAllowList.ValidateDevicePath("/dev/urandom"))

	assert.True(t, defaultDeviceAllowList.Allows("c", 1, 3))
	assert.False(t, defaultDeviceAllowList.Allows("b", 8, 0),
		"block device 8:0 (/dev/sda) must be rejected")
	assert.False(t, defaultDeviceAllowList.Allows("b", 259, 0),
		"block device 259:0 (nvme) must be rejected")
}

// Performance gate: 10k device judgments must stay well under 200 ms.
func TestDeviceAllowListPerformance(t *testing.T) {
	list := defaultDeviceAllowList

	start := time.Now()
	for i := 0; i < 10000; i++ {
		list.Allows("c", 1, int64(i%10))
	}
	tableElapsed := time.Since(start)
	require.Less(t, tableElapsed, 200*time.Millisecond,
		"10k table lookups took %v, limit is 200ms", tableElapsed)

	start = time.Now()
	for i := 0; i < 10000; i++ {
		require.NoError(t, list.ValidateDevicePath("/dev/null"))
	}
	pathElapsed := time.Since(start)
	require.Less(t, pathElapsed, 200*time.Millisecond,
		"10k path validations took %v, limit is 200ms", pathElapsed)
}

func BenchmarkDeviceAllowList(b *testing.B) {
	list := defaultDeviceAllowList
	b.Run("table", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			list.Allows("c", 1, int64(i%10))
		}
	})
	b.Run("path", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if err := list.ValidateDevicePath("/dev/null"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
