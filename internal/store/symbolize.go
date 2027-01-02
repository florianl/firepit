package store

import (
	"slices"
	"time"
	"unique"

	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"

	"github.com/florianl/firepit/internal/debuginfod"
)

const (
	frameTypeKey    = "profile.frame.type"
	frameTypeNative = "native"
	gnuBuildIDKey   = "process.executable.build_id.gnu"
)

// symbolizer gives function names to the native frames that a profiler sends
// as addresses. The profiler cannot name them if the executable has no symbols.
type symbolizer struct {
	client *debuginfod.Client
}

// nativeFrames adds the function names to the native locations of dict that
// have none. The views read stored dictionaries without a lock, thus dict does
// not change: the result is dict if there is no new name, else a copy with the
// names. pending reports that locations wait for the symbols of their
// executable.
func (s *symbolizer) nativeFrames(dict *profilespb.ProfilesDictionary) (out *profilespb.ProfilesDictionary, pending bool) {
	st := dict.StringTable
	// Attribute index → is the native frame type, and → GNU build ID.
	native := make([]bool, len(dict.AttributeTable))
	buildIDs := make([]string, len(dict.AttributeTable))
	hasNative := false
	for i, attr := range dict.AttributeTable {
		if attr == nil || attr.Value == nil {
			continue
		}
		switch Lookup(st, attr.KeyStrindex) {
		case frameTypeKey:
			native[i] = ResolveStringValue(st, attr.Value) == frameTypeNative
			hasNative = hasNative || native[i]
		case gnuBuildIDKey:
			buildIDs[i] = ResolveStringValue(st, attr.Value)
		}
	}
	if !hasNative {
		return dict, false
	}

	// Mapping index → symbols. One request for each mapping is sufficient.
	symbols := make([]*debuginfod.Symbols, len(dict.MappingTable))
	asked := make([]bool, len(dict.MappingTable))
	waits := make([]bool, len(dict.MappingTable))
	functions := make(map[string]int32) // name → index of the new function

	out = dict
	for i, loc := range dict.LocationTable {
		if loc == nil || len(loc.Lines) != 0 || loc.MappingIndex <= 0 ||
			int(loc.MappingIndex) >= len(dict.MappingTable) {
			continue
		}
		isNative := false
		for _, idx := range loc.AttributeIndices {
			isNative = isNative || Lookup(native, idx)
		}
		if !isNative {
			continue
		}

		m := loc.MappingIndex
		if !asked[m] {
			asked[m] = true
			for _, idx := range dict.MappingTable[m].GetAttributeIndices() {
				if id := Lookup(buildIDs, idx); id != "" {
					symbols[m] = s.client.Symbols(id)
					waits[m] = symbols[m] == nil
					break
				}
			}
		}
		if symbols[m] == nil {
			pending = pending || waits[m]
			continue
		}
		name := symbols[m].Lookup(loc.Address)
		if name == "" {
			continue
		}

		if out == dict {
			out = &profilespb.ProfilesDictionary{
				MappingTable:   dict.MappingTable,
				LocationTable:  slices.Clone(dict.LocationTable),
				FunctionTable:  slices.Clone(dict.FunctionTable),
				LinkTable:      dict.LinkTable,
				StringTable:    slices.Clone(dict.StringTable),
				AttributeTable: dict.AttributeTable,
				StackTable:     dict.StackTable,
			}
		}
		fn, ok := functions[name]
		if !ok {
			// Index 0 of each table means "not set".
			if len(out.StringTable) == 0 {
				out.StringTable = append(out.StringTable, "")
			}
			if len(out.FunctionTable) == 0 {
				out.FunctionTable = append(out.FunctionTable, &profilespb.Function{})
			}
			fn = int32(len(out.FunctionTable))
			out.FunctionTable = append(out.FunctionTable,
				&profilespb.Function{NameStrindex: int32(len(out.StringTable))})
			out.StringTable = append(out.StringTable, name)
			functions[name] = fn
		}
		out.LocationTable[i] = &profilespb.Location{
			MappingIndex:     loc.MappingIndex,
			Address:          loc.Address,
			AttributeIndices: loc.AttributeIndices,
			Lines:            []*profilespb.Line{{FunctionIndex: fn}},
		}
	}
	return out, pending
}

// The symbols of many executables arrive in a short time. Each pass builds the
// flame graphs of the changed profiles again, thus the passes have a distance.
const resymbolizeInterval = 5 * time.Second

// resymbolizeLoop adds the names to the stored profiles when new symbols
// arrive. Without it, one stack shows two times for the retention time: with
// addresses from the first profiles and with names from the later ones.
func (s *Store) resymbolizeLoop() {
	for {
		select {
		case <-s.done:
			return
		case <-s.symbolizer.client.Updated():
		}
		s.resymbolize()
		select {
		case <-s.done:
			return
		case <-time.After(resymbolizeInterval):
		}
	}
}

// resymbolize replaces the stored profiles that wait for symbols with copies
// that have the function names, if the symbols are there now.
func (s *Store) resymbolize() {
	s.mu.RLock()
	pending := make(map[*profilespb.ProfilesDictionary]bool)
	for _, entries := range s.entries {
		for _, e := range entries {
			if e.pending {
				pending[e.Dictionary] = true
			}
		}
	}
	s.mu.RUnlock()

	// Make the copies without the lock.
	type update struct {
		dict     *profilespb.ProfilesDictionary
		interned []unique.Handle[string]
		pending  bool
		grown    int64
		users    int64
	}
	updates := make(map[*profilespb.ProfilesDictionary]*update)
	for old := range pending {
		dict, stillPending := s.symbolizer.nativeFrames(old)
		if dict == old {
			continue
		}
		if s.demangler != nil {
			s.demangler.functionNames(dict)
		}
		updates[old] = &update{
			dict:     dict,
			interned: internStrings(dict.StringTable),
			pending:  stillPending,
			grown:    dictionarySize(dict) - dictionarySize(old),
		}
	}
	if len(updates) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entries := range s.entries {
		for _, e := range entries {
			if u := updates[e.Dictionary]; u != nil {
				u.users++
			}
		}
	}
	for typeStr, entries := range s.entries {
		// Readers get copies, so change in place.
		kept := entries[:0]
		var changed []ProfileEntry
		for _, e := range entries {
			u := updates[e.Dictionary]
			if u == nil {
				kept = append(kept, e)
				continue
			}
			grown := u.grown / u.users
			e.Dictionary, e.interned, e.pending = u.dict, u.interned, u.pending
			e.Size += grown
			s.totalBytes += grown
			changed = append(changed, e)
		}
		// A view keeps the profiles that it has by ID. The new IDs make it
		// drop the old version and add the new one.
		for i := range changed {
			s.lastID++
			changed[i].ID = s.lastID
		}
		s.entries[typeStr] = append(kept, changed...)
	}
	s.generation.Add(1)
	s.notifyChanged()
}
