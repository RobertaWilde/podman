package idmap

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	"go.podman.io/storage/pkg/idtools"
)

// ErrInvalidMapping is returned when a UID or GID mapping is unsafe or
// otherwise cannot represent a valid Linux user namespace mapping.
var ErrInvalidMapping = errors.New("invalid ID mapping")

// Kind identifies whether a mapping applies to user or group IDs.
type Kind string

const (
	UID Kind = "UID"
	GID Kind = "GID"
)

// Options controls optional validation checks.
type Options struct {
	// CriticalHostIDs are host IDs that must not be covered by a mapping.
	// A nil slice uses DefaultOptions' reserved IDs.
	CriticalHostIDs []uint32
	// AllowCriticalHostIDs disables all critical host ID checks. This is used
	// for rootless Podman mappings, where ID 0 is the root of Podman's own
	// user namespace rather than host root.
	AllowCriticalHostIDs bool
}

// DefaultOptions returns the default mapping validation policy.
func DefaultOptions() Options {
	return Options{CriticalHostIDs: []uint32{0}}
}

// Interval is a half-open range [Start, End) of IDs.
type Interval struct {
	Start uint64
	End   uint64
}

// Contains reports whether id is in the interval.
func (i Interval) Contains(id uint64) bool {
	return id >= i.Start && id < i.End
}

type indexedInterval struct {
	Interval
	index int
}

// ValidationError describes why a mapping was rejected.
type ValidationError struct {
	Kind   Kind
	Reason string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("invalid %s mapping: %s", e.Kind, e.Reason)
}

func (e *ValidationError) Unwrap() error {
	return ErrInvalidMapping
}

func newValidationError(kind Kind, format string, args ...any) error {
	return &ValidationError{Kind: kind, Reason: fmt.Sprintf(format, args...)}
}

// Validate checks mappings for malformed, out-of-bounds, overlapping, and
// reserved host ID ranges.
func Validate(mappings []idtools.IDMap, kind Kind) error {
	return ValidateWithOptions(mappings, kind, nil)
}

// ValidateWithOptions is Validate with an explicit policy. A nil options
// argument uses DefaultOptions.
func ValidateWithOptions(mappings []idtools.IDMap, kind Kind, options *Options) error {
	_, _, err := buildIntervals(mappings, kind, options)
	return err
}

// Set is an immutable, validated collection of ID mappings. It keeps both the
// container-ID and host-ID ranges as sorted interval sets, allowing fast
// conflict detection and forward/reverse lookups.
type Set struct {
	kind               Kind
	mappings           []idtools.IDMap
	containerIntervals []indexedInterval
	hostIntervals      []indexedInterval
}

// NewSet validates mappings and returns a queryable mapping set.
func NewSet(mappings []idtools.IDMap, kind Kind, options *Options) (*Set, error) {
	containerIntervals, hostIntervals, err := buildIntervals(mappings, kind, options)
	if err != nil {
		return nil, err
	}
	return &Set{
		kind:               kind,
		mappings:           slices.Clone(mappings),
		containerIntervals: containerIntervals,
		hostIntervals:      hostIntervals,
	}, nil
}

// Kind returns whether this set contains UID or GID mappings.
func (s *Set) Kind() Kind {
	return s.kind
}

// Mappings returns a copy of the validated mappings in their original order.
func (s *Set) Mappings() []idtools.IDMap {
	return slices.Clone(s.mappings)
}

// ContainerIntervals returns the set of container ID ranges.
func (s *Set) ContainerIntervals() []Interval {
	return intervalsWithoutIndexes(s.containerIntervals)
}

// HostIntervals returns the set of host ID ranges.
func (s *Set) HostIntervals() []Interval {
	return intervalsWithoutIndexes(s.hostIntervals)
}

// ContainerToHost resolves a container ID to its host ID.
func (s *Set) ContainerToHost(containerID int) (int, bool) {
	interval, ok := lookup(s.containerIntervals, containerID)
	if !ok {
		return 0, false
	}
	mapping := s.mappings[interval.index]
	offset := uint64(containerID) - uint64(mapping.ContainerID)
	return int(uint64(mapping.HostID) + offset), true
}

// HostToContainer resolves a host ID to its container ID.
func (s *Set) HostToContainer(hostID int) (int, bool) {
	interval, ok := lookup(s.hostIntervals, hostID)
	if !ok {
		return 0, false
	}
	mapping := s.mappings[interval.index]
	offset := uint64(hostID) - uint64(mapping.HostID)
	return int(uint64(mapping.ContainerID) + offset), true
}

// IntersectsContainer reports whether two sets use any of the same container
// ID ranges.
func (s *Set) IntersectsContainer(other *Set) bool {
	return intervalSetsIntersect(s.containerIntervals, other.containerIntervals)
}

// IntersectsHost reports whether two sets use any of the same host ID ranges.
func (s *Set) IntersectsHost(other *Set) bool {
	return intervalSetsIntersect(s.hostIntervals, other.hostIntervals)
}

const (
	maxID  = uint64(math.MaxUint32)
	maxEnd = maxID + 1
)

func buildIntervals(mappings []idtools.IDMap, kind Kind, options *Options) ([]indexedInterval, []indexedInterval, error) {
	if kind != UID && kind != GID {
		return nil, nil, newValidationError(kind, "unsupported mapping kind")
	}

	policy := DefaultOptions()
	if options != nil {
		policy = *options
		if !policy.AllowCriticalHostIDs && policy.CriticalHostIDs == nil {
			policy.CriticalHostIDs = DefaultOptions().CriticalHostIDs
		}
	}

	containerIntervals := make([]indexedInterval, 0, len(mappings))
	hostIntervals := make([]indexedInterval, 0, len(mappings))
	for i, mapping := range mappings {
		containerRange, hostRange, err := validateMapping(mapping, kind, i)
		if err != nil {
			return nil, nil, err
		}
		containerIntervals = append(containerIntervals, containerRange)
		hostIntervals = append(hostIntervals, hostRange)

		if !policy.AllowCriticalHostIDs {
			for _, criticalID := range policy.CriticalHostIDs {
				if hostRange.Contains(uint64(criticalID)) {
					return nil, nil, newValidationError(kind,
						"host range [%d, %d) contains reserved host ID %d",
						hostRange.Start, hostRange.End, criticalID)
				}
			}
		}
	}

	sortIntervals(containerIntervals)
	sortIntervals(hostIntervals)
	if err := detectOverlap(containerIntervals, kind, "container"); err != nil {
		return nil, nil, err
	}
	if err := detectOverlap(hostIntervals, kind, "host"); err != nil {
		return nil, nil, err
	}
	return containerIntervals, hostIntervals, nil
}

func validateMapping(mapping idtools.IDMap, kind Kind, index int) (indexedInterval, indexedInterval, error) {
	if mapping.Size <= 0 {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "mapping %d has invalid size %d", index, mapping.Size)
	}
	if mapping.ContainerID < 0 {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "mapping %d has negative container ID %d", index, mapping.ContainerID)
	}
	if mapping.HostID < 0 {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "mapping %d has negative host ID %d", index, mapping.HostID)
	}

	containerStart := uint64(mapping.ContainerID)
	hostStart := uint64(mapping.HostID)
	containerEnd := containerStart + uint64(mapping.Size)
	hostEnd := hostStart + uint64(mapping.Size)

	if containerStart > maxID {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "container ID %d exceeds maximum ID %d", containerStart, maxID)
	}
	if hostStart > maxID {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "host ID %d exceeds maximum ID %d", hostStart, maxID)
	}
	if containerEnd > maxEnd {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "container range [%d, %d) exceeds maximum ID %d", containerStart, containerEnd, maxID)
	}
	if hostEnd > maxEnd {
		return indexedInterval{}, indexedInterval{},
			newValidationError(kind, "host range [%d, %d) exceeds maximum ID %d", hostStart, hostEnd, maxID)
	}

	return indexedInterval{
			Interval: Interval{Start: containerStart, End: containerEnd},
			index:    index,
		}, indexedInterval{
			Interval: Interval{Start: hostStart, End: hostEnd},
			index:    index,
		}, nil
}

func sortIntervals(intervals []indexedInterval) {
	slices.SortFunc(intervals, func(a, b indexedInterval) int {
		if a.Start < b.Start {
			return -1
		}
		if a.Start > b.Start {
			return 1
		}
		if a.End < b.End {
			return -1
		}
		if a.End > b.End {
			return 1
		}
		return 0
	})
}

func detectOverlap(intervals []indexedInterval, kind Kind, side string) error {
	if len(intervals) < 2 {
		return nil
	}

	maxEndInterval := intervals[0]
	for _, interval := range intervals[1:] {
		if interval.Start < maxEndInterval.End {
			return newValidationError(kind,
				"%s range [%d, %d) overlaps %s range [%d, %d)",
				side, interval.Start, interval.End,
				side, maxEndInterval.Start, maxEndInterval.End)
		}
		if interval.End > maxEndInterval.End {
			maxEndInterval = interval
		}
	}
	return nil
}

func lookup(intervals []indexedInterval, id int) (indexedInterval, bool) {
	if id < 0 {
		return indexedInterval{}, false
	}
	target := uint64(id)
	i := sort.Search(len(intervals), func(i int) bool {
		return intervals[i].Start > target
	}) - 1
	if i < 0 || !intervals[i].Contains(target) {
		return indexedInterval{}, false
	}
	return intervals[i], true
}

func intervalsWithoutIndexes(intervals []indexedInterval) []Interval {
	result := make([]Interval, len(intervals))
	for i, interval := range intervals {
		result[i] = interval.Interval
	}
	return result
}

func intervalSetsIntersect(a, b []indexedInterval) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i].End <= b[j].Start:
			i++
		case b[j].End <= a[i].Start:
			j++
		default:
			return true
		}
	}
	return false
}
