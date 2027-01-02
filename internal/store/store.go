// Package store provides a thread-safe rolling buffer for OTel profiles grouped by sample type with automatic TTL-based cleanup.
package store

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unique"
	"unsafe"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"

	"github.com/florianl/firepit/internal/debuginfod"
)

type ProfileEntry struct {
	// ID is assigned in ascending order, keeping entries sorted by ID.
	ID                 uint64
	CreatedAt          time.Time
	Profile            *profilespb.Profile
	Dictionary         *profilespb.ProfilesDictionary
	ResourceAttributes []*commonpb.KeyValue
	// SampleAttributeKeys holds the sorted keys of attributes referenced by
	// the samples of Profile.
	SampleAttributeKeys []string
	Size                int64
	// interned keeps the strings of Dictionary interned while the entry is stored.
	interned []unique.Handle[string]
	// pending reports that native frames of Dictionary wait for their symbols.
	pending bool
}

// internStrings replaces the strings of table with interned copies and returns
// their handles. Dictionaries of different requests largely repeat the same
// strings, so this keeps a single copy of each.
func internStrings(table []string) []unique.Handle[string] {
	handles := make([]unique.Handle[string], len(table))
	for i, s := range table {
		handles[i] = unique.Make(s)
		table[i] = handles[i].Value()
	}
	return handles
}

// Lookup returns table[idx], or the zero value if idx is out of range.
func Lookup[T any](table []T, idx int32) T {
	if idx < 0 || int(idx) >= len(table) {
		var zero T
		return zero
	}
	return table[idx]
}

// ResolveKey returns the key of kv. A reference into the string table
// (key_strindex) takes precedence over the inline key.
func ResolveKey(st []string, kv *commonpb.KeyValue) string {
	if idx := kv.GetKeyStrindex(); idx != 0 {
		return Lookup(st, idx)
	}
	return kv.GetKey()
}

// ResolveStringValue returns the string value of v, resolving
// string_value_strindex against the string table if set.
func ResolveStringValue(st []string, v *commonpb.AnyValue) string {
	if ref, ok := v.GetValue().(*commonpb.AnyValue_StringValueStrindex); ok {
		return Lookup(st, ref.StringValueStrindex)
	}
	return v.GetStringValue()
}

// ResolveValue returns the scalar value v as string, or "" if v is not a scalar.
func ResolveValue(st []string, v *commonpb.AnyValue) string {
	switch val := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue, *commonpb.AnyValue_StringValueStrindex:
		return ResolveStringValue(st, v)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(val.IntValue, 10)
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(val.BoolValue)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(val.DoubleValue, 'g', -1, 64)
	}
	return ""
}

// ResourceAttribute is a scalar resource attribute usable as filter.
type ResourceAttribute struct {
	Key   string
	Value string
}

// String returns the filter form "key:value".
func (a ResourceAttribute) String() string {
	return a.Key + ":" + a.Value
}

func compareResourceAttributes(a, b ResourceAttribute) int {
	return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Value, b.Value))
}

// collectResourceAttributes adds the scalar attributes in attrs to seen.
func collectResourceAttributes(seen map[ResourceAttribute]bool, st []string, attrs []*commonpb.KeyValue) {
	for _, attr := range attrs {
		if attr.GetValue() == nil {
			continue
		}
		if key, value := ResolveKey(st, attr), ResolveValue(st, attr.Value); key != "" && value != "" {
			seen[ResourceAttribute{Key: key, Value: value}] = true
		}
	}
}

// MatchResourceFilters reports whether attrs match all "key:value" filters.
// Filters without a colon are ignored.
func MatchResourceFilters(st []string, attrs []*commonpb.KeyValue, filters []string) bool {
	for _, filter := range filters {
		if !strings.Contains(filter, ":") {
			continue
		}
		matched := false
		for _, attr := range attrs {
			if attr.GetValue() == nil {
				continue
			}
			key := ResolveKey(st, attr)
			// Keys and values may contain colons, so match by prefix
			// instead of splitting the filter.
			if rest, ok := strings.CutPrefix(filter, key); !ok || !strings.HasPrefix(rest, ":") {
				continue
			}
			if value := ResolveValue(st, attr.Value); value != "" && filter[len(key)+1:] == value {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// collectAttributeKeys adds the keys of all resource attributes in attrs to seen.
func collectAttributeKeys(seen map[string]bool, st []string, attrs []*commonpb.KeyValue) {
	for _, attr := range attrs {
		if key := ResolveKey(st, attr); key != "" {
			seen[key] = true
		}
	}
}

// sampleAttributeKeys returns the sorted keys of all attributes referenced by
// the samples of profile.
func sampleAttributeKeys(profile *profilespb.Profile, dict *profilespb.ProfilesDictionary) []string {
	seenIdx := make(map[int32]bool)
	seen := make(map[string]bool)
	for _, sample := range profile.Samples {
		for _, idx := range sample.GetAttributeIndices() {
			if seenIdx[idx] {
				continue
			}
			seenIdx[idx] = true
			if key := Lookup(dict.StringTable, Lookup(dict.AttributeTable, idx).GetKeyStrindex()); key != "" {
				seen[key] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

type Store struct {
	mu              sync.RWMutex
	entries         map[string][]ProfileEntry // sample type → profile entries
	resourceAttrs   []ResourceAttribute
	attributeKeys   []string
	maxAge          time.Duration
	cleanupInterval time.Duration
	maxMemory       int64 // 0 = unlimited
	demangler       *demangler
	symbolizer      *symbolizer // nil = off
	totalBytes      int64
	lastID          uint64 // guarded by mu
	generation      atomic.Uint64
	changed         chan struct{} // closed and replaced on every change
	done            chan struct{}

	// Counters for Metrics, guarded by mu except droppedRequests.
	addedProfiles   uint64
	expiredProfiles uint64
	evictedProfiles uint64
	droppedRequests atomic.Uint64
}

// Metrics is a snapshot of the store state and counters.
type Metrics struct {
	Profiles        int
	SampleTypes     int
	Bytes           int64
	MaxBytes        int64 // 0 if unlimited
	AddedProfiles   uint64
	ExpiredProfiles uint64 // removed after the retention time
	EvictedProfiles uint64 // removed to meet the memory limit
	DroppedRequests uint64 // requests without dictionary
	// Debuginfod is nil if the store does not use a debuginfod server.
	Debuginfod *debuginfod.Metrics
}

// Metrics returns the current metrics of the store.
func (s *Store) Metrics() Metrics {
	s.mu.RLock()
	defer s.mu.RUnlock()

	m := Metrics{
		SampleTypes:     len(s.entries),
		Bytes:           s.totalBytes,
		MaxBytes:        s.maxMemory,
		AddedProfiles:   s.addedProfiles,
		ExpiredProfiles: s.expiredProfiles,
		EvictedProfiles: s.evictedProfiles,
		DroppedRequests: s.droppedRequests.Load(),
	}
	for _, entries := range s.entries {
		m.Profiles += len(entries)
	}
	if s.symbolizer != nil {
		dm := s.symbolizer.client.Metrics()
		m.Debuginfod = &dm
	}
	return m
}

// Option configures a Store.
type Option func(*Store)

// WithoutDemangle makes the store keep function names as the profiler sent them.
func WithoutDemangle() Option {
	return func(s *Store) { s.demangler = nil }
}

// WithDebuginfod makes the store get the function names of native frames from
// the debuginfod server at url.
func WithDebuginfod(url string) Option {
	return func(s *Store) { s.symbolizer = &symbolizer{client: debuginfod.New(url)} }
}

// New creates a new Store with the specified max age, cleanup interval, and max memory.
// maxMemory of 0 means unlimited.
func New(maxAge, cleanupInterval time.Duration, maxMemory int64, opts ...Option) *Store {
	s := &Store{
		entries:         make(map[string][]ProfileEntry),
		maxAge:          maxAge,
		cleanupInterval: cleanupInterval,
		maxMemory:       maxMemory,
		demangler:       &demangler{},
		changed:         make(chan struct{}),
		done:            make(chan struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	go s.cleanupLoop()
	if s.symbolizer != nil {
		go s.resymbolizeLoop()
	}
	return s
}

// Add stores profiles with their dictionary, or discards them if dictionary is
// nil. The store takes ownership of both. It adds function names to native
// frames if WithDebuginfod is set, now or when their symbols arrive, demangles C++ and Rust function names
// unless WithoutDemangle is set, and interns the dictionary strings.
func (s *Store) Add(resourceProfiles []*profilespb.ResourceProfiles, dictionary *profilespb.ProfilesDictionary) {
	if dictionary == nil {
		s.droppedRequests.Add(1)
		return
	}

	// The names from the symbolizer are mangled, thus it goes first.
	pending := false
	if s.symbolizer != nil {
		dictionary, pending = s.symbolizer.nativeFrames(dictionary)
	}
	if s.demangler != nil {
		s.demangler.functionNames(dictionary)
	}
	interned := internStrings(dictionary.StringTable)

	// Prepare entries without holding the lock.
	type newEntry struct {
		key   string
		entry ProfileEntry
	}
	var newEntries []newEntry

	st := dictionary.StringTable
	seenResourceAttrs := make(map[ResourceAttribute]bool)
	seenAttributeKeys := make(map[string]bool)
	// Shared data is accounted in equal shares to the profiles using it.
	numProfiles := 0
	for _, rp := range resourceProfiles {
		numProfiles += countProfiles(rp)
	}
	var dictShare int64
	if numProfiles > 0 {
		dictShare = dictionarySize(dictionary) / int64(numProfiles)
	}

	for _, rp := range resourceProfiles {
		if rp == nil {
			continue
		}

		var resAttrs []*commonpb.KeyValue
		var resShare int64
		if n := countProfiles(rp); n > 0 {
			resShare = resourceSize(rp.Resource) / int64(n)
		}
		if rp.Resource != nil {
			resAttrs = rp.Resource.Attributes
		}
		stored := false

		for _, sp := range rp.ScopeProfiles {
			if sp == nil {
				continue
			}
			for _, profile := range sp.Profiles {
				if profile == nil {
					continue
				}

				typeStr := "unknown"
				unitStr := ""
				if profile.SampleType != nil {
					typeStr = Lookup(st, profile.SampleType.TypeStrindex)
					if typeStr == "" {
						typeStr = "unknown"
					}
					unitStr = Lookup(st, profile.SampleType.UnitStrindex)
				}

				key := typeStr
				if unitStr != "" {
					key = typeStr + "(" + unitStr + ")"
				}

				sampleKeys := sampleAttributeKeys(profile, dictionary)
				for _, k := range sampleKeys {
					seenAttributeKeys[k] = true
				}

				entry := ProfileEntry{
					CreatedAt:           time.Unix(0, int64(profile.TimeUnixNano)),
					Profile:             profile,
					Dictionary:          dictionary,
					ResourceAttributes:  resAttrs,
					SampleAttributeKeys: sampleKeys,
					interned:            interned,
					pending:             pending,
				}
				entry.Size = int64(unsafe.Sizeof(entry)) + stringsSize(sampleKeys) +
					profileSize(profile) + dictShare + resShare
				newEntries = append(newEntries, newEntry{key, entry})
				stored = true
			}
		}

		if stored {
			collectResourceAttributes(seenResourceAttrs, st, resAttrs)
			collectAttributeKeys(seenAttributeKeys, st, resAttrs)
		}
	}

	if len(newEntries) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, e := range newEntries {
		// Assign IDs under the lock to keep entries sorted.
		s.lastID++
		e.entry.ID = s.lastID
		s.entries[e.key] = append(s.entries[e.key], e.entry)
		s.totalBytes += e.entry.Size
		s.addedProfiles++
	}
	s.resourceAttrs = mergeSorted(s.resourceAttrs, seenResourceAttrs, compareResourceAttributes)
	s.attributeKeys = mergeSorted(s.attributeKeys, seenAttributeKeys, strings.Compare)
	s.generation.Add(1)
	s.notifyChanged()
}

// Clear removes all profiles and returns their count.
func (s *Store) Clear() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	for _, entries := range s.entries {
		removed += len(entries)
	}
	if removed == 0 {
		return 0
	}

	// Keep lastID, because readers ignore profiles that have an old ID.
	clear(s.entries)
	s.totalBytes = 0
	s.resourceAttrs = nil
	s.attributeKeys = nil
	s.generation.Add(1)
	s.notifyChanged()
	return removed
}

// Generation returns a counter that changes whenever profiles are added or removed.
func (s *Store) Generation() uint64 {
	return s.generation.Load()
}

// Changed returns a channel that is closed on the next change of the stored
// profiles. Get it before reading the store to not miss a change.
func (s *Store) Changed() <-chan struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.changed
}

// notifyChanged wakes up waiters on Changed. s.mu must be held.
func (s *Store) notifyChanged() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// mergeSorted returns the sorted union of sorted and seen without modifying sorted.
func mergeSorted[T comparable](sorted []T, seen map[T]bool, compare func(a, b T) int) []T {
	var missing []T
	for k := range seen {
		if _, found := slices.BinarySearchFunc(sorted, k, compare); !found {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return sorted
	}
	merged := make([]T, 0, len(sorted)+len(missing))
	merged = append(append(merged, sorted...), missing...)
	slices.SortFunc(merged, compare)
	return merged
}

// countProfiles returns the number of non-nil profiles in rp.
func countProfiles(rp *profilespb.ResourceProfiles) int {
	n := 0
	for _, sp := range rp.GetScopeProfiles() {
		for _, profile := range sp.GetProfiles() {
			if profile != nil {
				n++
			}
		}
	}
	return n
}

func (s *Store) SampleTypes() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return slices.Sorted(maps.Keys(s.entries))
}

func (s *Store) ProfileEntries(sampleType string) []ProfileEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := s.entries[sampleType]
	result := make([]ProfileEntry, len(entries))
	copy(result, entries)
	return result
}

// ResourceTypes returns the resource attributes in filter form "key:value".
func (s *Store) ResourceTypes() []string {
	attrs := s.ResourceAttributes()
	if len(attrs) == 0 {
		return nil
	}
	types := make([]string, len(attrs))
	for i, attr := range attrs {
		types[i] = attr.String()
	}
	// Distinct attributes may collide, e.g. a:b:c
	slices.Sort(types)
	return slices.Compact(types)
}

// ResourceAttributes returns the sorted resource attributes usable as filter.
// The returned slice must not be modified.
func (s *Store) ResourceAttributes() []ResourceAttribute {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.resourceAttrs
}

// AttributeKeys returns the sorted keys of all resource and sample attributes
// of the stored profiles.
func (s *Store) AttributeKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.attributeKeys
}

func (s *Store) Stats() (count int, minTime, maxTime time.Time, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, entries := range s.entries {
		count += len(entries)
		for _, e := range entries {
			if !ok || e.CreatedAt.Before(minTime) {
				minTime = e.CreatedAt
			}
			if !ok || e.CreatedAt.After(maxTime) {
				maxTime = e.CreatedAt
			}
			ok = true
		}
	}
	return count, minTime, maxTime, ok
}

func (s *Store) cleanupLoop() {
	ticker := time.NewTicker(s.cleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.cleanup()
		case <-s.done:
			return
		}
	}
}

func (s *Store) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	if s.maxAge > 0 {
		now := time.Now()
		for typeStr := range s.entries {
			n := s.removeEntries(typeStr, func(_ int, e ProfileEntry) bool {
				return now.Sub(e.CreatedAt) >= s.maxAge
			})
			s.expiredProfiles += uint64(n)
			removed += n
		}
	}

	if s.maxMemory > 0 && s.totalBytes > s.maxMemory {
		removed += s.evictOldest()
	}

	if removed == 0 {
		// Add keeps the filter attributes up to date.
		return
	}
	s.generation.Add(1)
	s.notifyChanged()

	seenResourceAttrs := make(map[ResourceAttribute]bool)
	seenAttributeKeys := make(map[string]bool)
	for st := range s.entries {
		for _, entry := range s.entries[st] {
			strTable := entry.Dictionary.GetStringTable()
			collectResourceAttributes(seenResourceAttrs, strTable, entry.ResourceAttributes)
			collectAttributeKeys(seenAttributeKeys, strTable, entry.ResourceAttributes)
			for _, k := range entry.SampleAttributeKeys {
				seenAttributeKeys[k] = true
			}
		}
	}
	s.resourceAttrs = slices.SortedFunc(maps.Keys(seenResourceAttrs), compareResourceAttributes)
	s.attributeKeys = slices.Sorted(maps.Keys(seenAttributeKeys))
}

// removeEntries removes the entries of typeStr for which remove reports true,
// accounts their size and returns their count. s.mu must be held.
func (s *Store) removeEntries(typeStr string, remove func(i int, e ProfileEntry) bool) int {
	entries := s.entries[typeStr]
	// Readers get copies, so filter in place.
	kept := entries[:0]
	for i, e := range entries {
		if remove(i, e) {
			s.totalBytes -= e.Size
		} else {
			kept = append(kept, e)
		}
	}
	n := len(entries) - len(kept)
	if n == 0 {
		return 0
	}
	// Release removed profiles.
	clear(entries[len(kept):])
	if len(kept) > 0 {
		s.entries[typeStr] = kept
	} else {
		delete(s.entries, typeStr)
	}
	return n
}

// evictOldest removes the oldest profiles to meet the memory limit and returns their count.
func (s *Store) evictOldest() int {
	type ref struct {
		typeStr   string
		idx       int
		createdAt time.Time
		size      int64
	}
	var all []ref
	for typeStr, entries := range s.entries {
		for i, e := range entries {
			all = append(all, ref{typeStr, i, e.CreatedAt, e.Size})
		}
	}
	slices.SortFunc(all, func(a, b ref) int {
		return a.createdAt.Compare(b.createdAt)
	})

	// Mark first, then compact each sample type in one pass.
	evict := make(map[string][]bool)
	dropped := 0
	var freed int64
	for _, item := range all {
		if s.totalBytes-freed <= s.maxMemory {
			break
		}
		marks := evict[item.typeStr]
		if marks == nil {
			marks = make([]bool, len(s.entries[item.typeStr]))
			evict[item.typeStr] = marks
		}
		marks[item.idx] = true
		freed += item.size
		dropped++
	}
	s.evictedProfiles += uint64(dropped)

	for typeStr, marks := range evict {
		s.removeEntries(typeStr, func(i int, _ ProfileEntry) bool { return marks[i] })
	}

	if dropped > 0 {
		slog.Warn("Evicted profiles due to memory limit", "dropped", dropped, "max_memory", s.maxMemory, "current_bytes", s.totalBytes)
	}
	return dropped
}

func (s *Store) Close() {
	close(s.done)
	if s.symbolizer != nil {
		s.symbolizer.client.Close()
	}
}
