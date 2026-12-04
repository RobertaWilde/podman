package idmap

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.podman.io/storage/pkg/idtools"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name     string
		mappings []idtools.IDMap
		options  *Options
		err      string
	}{
		{
			name: "multi-range with gaps is valid",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 10},
				{ContainerID: 20, HostID: 2000, Size: 5},
			},
		},
		{
			name: "adjacent ranges are valid",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 10},
				{ContainerID: 10, HostID: 1010, Size: 10},
			},
		},
		{
			name: "last valid host ID",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: math.MaxUint32, Size: 1},
			},
		},
		{
			name: "container range overlap",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 10},
				{ContainerID: 5, HostID: 2000, Size: 10},
			},
			err: "container range [5, 15) overlaps container range [0, 10)",
		},
		{
			name: "container range overlap with earlier long range",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 100},
				{ContainerID: 10, HostID: 2000, Size: 10},
				{ContainerID: 20, HostID: 3000, Size: 10},
			},
			err: "container range [10, 20) overlaps container range [0, 100)",
		},
		{
			name: "host range overlap",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 10},
				{ContainerID: 10, HostID: 1005, Size: 10},
			},
			err: "host range [1005, 1015) overlaps host range [1000, 1010)",
		},
		{
			name: "maps to host root",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 0, Size: 1},
			},
			err: "host range [0, 1) contains reserved host ID 0",
		},
		{
			name: "maps another container ID to host root",
			mappings: []idtools.IDMap{
				{ContainerID: 42, HostID: 0, Size: 1},
			},
			err: "host range [0, 1) contains reserved host ID 0",
		},
		{
			name: "container range out of bounds",
			mappings: []idtools.IDMap{
				{ContainerID: math.MaxUint32, HostID: 1000, Size: 2},
			},
			err: "container range [4294967295, 4294967297) exceeds maximum ID 4294967295",
		},
		{
			name: "host range out of bounds",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: math.MaxUint32, Size: 2},
			},
			err: "host range [4294967295, 4294967297) exceeds maximum ID 4294967295",
		},
		{
			name: "negative container ID",
			mappings: []idtools.IDMap{
				{ContainerID: -1, HostID: 1000, Size: 1},
			},
			err: "mapping 0 has negative container ID -1",
		},
		{
			name: "negative host ID",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: -1, Size: 1},
			},
			err: "mapping 0 has negative host ID -1",
		},
		{
			name: "zero size",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 0},
			},
			err: "mapping 0 has invalid size 0",
		},
		{
			name: "configurable critical host ID",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 1000, Size: 10},
			},
			options: &Options{CriticalHostIDs: []uint32{1005}},
			err:     "host range [1000, 1010) contains reserved host ID 1005",
		},
		{
			name: "critical host ID checks can be disabled",
			mappings: []idtools.IDMap{
				{ContainerID: 0, HostID: 0, Size: 1},
			},
			options: &Options{AllowCriticalHostIDs: true},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateWithOptions(test.mappings, UID, test.options)
			if test.err == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrInvalidMapping))
			assert.Contains(t, err.Error(), test.err)
		})
	}
}

func TestSetResolve(t *testing.T) {
	mappings := []idtools.IDMap{
		{ContainerID: 20, HostID: 2000, Size: 5},
		{ContainerID: 0, HostID: 1000, Size: 10},
	}
	set, err := NewSet(mappings, UID, nil)
	require.NoError(t, err)

	hostID, ok := set.ContainerToHost(0)
	require.True(t, ok)
	assert.Equal(t, 1000, hostID)

	hostID, ok = set.ContainerToHost(9)
	require.True(t, ok)
	assert.Equal(t, 1009, hostID)

	hostID, ok = set.ContainerToHost(20)
	require.True(t, ok)
	assert.Equal(t, 2000, hostID)

	_, ok = set.ContainerToHost(10)
	assert.False(t, ok)

	containerID, ok := set.HostToContainer(1009)
	require.True(t, ok)
	assert.Equal(t, 9, containerID)

	containerID, ok = set.HostToContainer(2004)
	require.True(t, ok)
	assert.Equal(t, 24, containerID)

	_, ok = set.HostToContainer(1010)
	assert.False(t, ok)

	assert.Equal(t, []Interval{{Start: 0, End: 10}, {Start: 20, End: 25}}, set.ContainerIntervals())
	assert.Equal(t, []Interval{{Start: 1000, End: 1010}, {Start: 2000, End: 2005}}, set.HostIntervals())
}

func TestValidateGID(t *testing.T) {
	err := Validate([]idtools.IDMap{
		{ContainerID: 0, HostID: 0, Size: 1},
	}, GID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidMapping))
	assert.Contains(t, err.Error(), "invalid GID mapping")
}

func TestSetIntersection(t *testing.T) {
	first, err := NewSet([]idtools.IDMap{
		{ContainerID: 0, HostID: 1000, Size: 10},
	}, UID, nil)
	require.NoError(t, err)

	second, err := NewSet([]idtools.IDMap{
		{ContainerID: 20, HostID: 1020, Size: 10},
	}, UID, nil)
	require.NoError(t, err)

	assert.False(t, first.IntersectsContainer(second))
	assert.False(t, first.IntersectsHost(second))

	second, err = NewSet([]idtools.IDMap{
		{ContainerID: 5, HostID: 1020, Size: 10},
	}, UID, nil)
	require.NoError(t, err)
	assert.True(t, first.IntersectsContainer(second))
	assert.False(t, first.IntersectsHost(second))

	second, err = NewSet([]idtools.IDMap{
		{ContainerID: 20, HostID: 1005, Size: 10},
	}, UID, nil)
	require.NoError(t, err)
	assert.False(t, first.IntersectsContainer(second))
	assert.True(t, first.IntersectsHost(second))
}

func TestValidate10000MappingsUnder200ms(t *testing.T) {
	mappings := make([]idtools.IDMap, 10000)
	for i := range mappings {
		mappings[i] = idtools.IDMap{
			ContainerID: i * 2,
			HostID:      i*2 + 1,
			Size:        1,
		}
	}

	start := time.Now()
	err := ValidateWithOptions(mappings, UID, &Options{AllowCriticalHostIDs: true})
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.Less(t, elapsed, 200*time.Millisecond, "10,000 mapping validation took %s", elapsed)
}

func TestValidate10000ConflictingMappingsUnder200ms(t *testing.T) {
	mappings := make([]idtools.IDMap, 10000)
	for i := range mappings {
		mappings[i] = idtools.IDMap{
			ContainerID: i,
			HostID:      i + 1,
			Size:        1,
		}
	}
	mappings[len(mappings)-1].ContainerID = 0

	start := time.Now()
	err := ValidateWithOptions(mappings, GID, &Options{AllowCriticalHostIDs: true})
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidMapping))
	assert.Less(t, elapsed, 200*time.Millisecond, "10,000 mapping conflict detection took %s", elapsed)
}

func BenchmarkValidate10000Mappings(b *testing.B) {
	mappings := make([]idtools.IDMap, 10000)
	for i := range mappings {
		mappings[i] = idtools.IDMap{
			ContainerID: i * 2,
			HostID:      i*2 + 1,
			Size:        1,
		}
	}

	b.ResetTimer()
	for range b.N {
		if err := ValidateWithOptions(mappings, UID, &Options{AllowCriticalHostIDs: true}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidate10000ConflictingMappings(b *testing.B) {
	mappings := make([]idtools.IDMap, 10000)
	for i := range mappings {
		mappings[i] = idtools.IDMap{
			ContainerID: i,
			HostID:      i + 1,
			Size:        1,
		}
	}
	mappings[len(mappings)-1].ContainerID = 0

	b.ResetTimer()
	for range b.N {
		if err := ValidateWithOptions(mappings, GID, &Options{AllowCriticalHostIDs: true}); !errors.Is(err, ErrInvalidMapping) {
			b.Fatalf("expected ErrInvalidMapping, got %v", err)
		}
	}
}
