package store

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"
)

// symbolSections returns the .symtab and .strtab content of an executable with
// one global function for each name. The functions are 0x100 bytes long and
// start at 0x1000.
func symbolSections(names ...string) (symtab, strtab []byte) {
	symtab = make([]byte, 24)
	strtab = []byte{0}
	for i, name := range names {
		sym := make([]byte, 24)
		binary.LittleEndian.PutUint32(sym[0:], uint32(len(strtab)))
		sym[4] = 1<<4 | 2 // global function
		binary.LittleEndian.PutUint16(sym[6:], 1)
		binary.LittleEndian.PutUint64(sym[8:], 0x1000+uint64(i)*0x100)
		binary.LittleEndian.PutUint64(sym[16:], 0x100)
		symtab = append(symtab, sym...)
		strtab = append(append(strtab, name...), 0)
	}
	return symtab, strtab
}

func stringAttr(key int32, value string) *profilespb.KeyValueAndUnit {
	return &profilespb.KeyValueAndUnit{
		KeyStrindex: key,
		Value:       &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}},
	}
}

func TestAddSymbolizesNativeFrames(t *testing.T) {
	const buildID = "0123456789abcdef0123456789abcdef01234567"
	symtab, strtab := symbolSections("main", "_ZN2at6native4fillIfEEvT_")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/buildid/" + buildID + "/debuginfo":
		case "/buildid/" + buildID + "/section/.symtab":
			w.Write(symtab)
		case "/buildid/" + buildID + "/section/.strtab":
			w.Write(strtab)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := New(time.Minute, time.Hour, 0, WithDebuginfod(srv.URL))
	defer s.Close()

	newDict := func() *profilespb.ProfilesDictionary {
		return &profilespb.ProfilesDictionary{
			StringTable: []string{"", "cpu", "count", frameTypeKey, gnuBuildIDKey, "kernel_func"},
			AttributeTable: []*profilespb.KeyValueAndUnit{
				{},
				stringAttr(3, "native"),
				stringAttr(3, "kernel"),
				stringAttr(4, buildID),
			},
			MappingTable: []*profilespb.Mapping{
				{},
				{AttributeIndices: []int32{3}},
				{}, // no build ID
			},
			FunctionTable: []*profilespb.Function{{}, {NameStrindex: 5}},
			LocationTable: []*profilespb.Location{
				{},
				{MappingIndex: 1, Address: 0x1010, AttributeIndices: []int32{1}},
				{MappingIndex: 1, Address: 0x1020, AttributeIndices: []int32{1}},
				{MappingIndex: 1, Address: 0x1100, AttributeIndices: []int32{1}},
				// Not in a function of the executable.
				{MappingIndex: 1, Address: 0x9000, AttributeIndices: []int32{1}},
				{MappingIndex: 2, Address: 0x1010, AttributeIndices: []int32{1}},
				// Not a native frame.
				{MappingIndex: 1, Address: 0x1010, AttributeIndices: []int32{2}},
				// The profiler gave the name.
				{MappingIndex: 1, Address: 0x1010, AttributeIndices: []int32{1}, Lines: []*profilespb.Line{{FunctionIndex: 1}}},
			},
		}
	}
	add := func() *profilespb.ProfilesDictionary {
		dict := newDict()
		s.Add([]*profilespb.ResourceProfiles{{ScopeProfiles: []*profilespb.ScopeProfiles{{
			Profiles: []*profilespb.Profile{{SampleType: &profilespb.ValueType{TypeStrindex: 1, UnitStrindex: 2}}},
		}}}}, dict)
		return dict
	}
	names := func(dict *profilespb.ProfilesDictionary) []string {
		var got []string
		for _, loc := range dict.LocationTable[1:] {
			name := ""
			if len(loc.Lines) == 1 {
				fn := dict.FunctionTable[loc.Lines[0].FunctionIndex]
				name = dict.StringTable[fn.NameStrindex]
			}
			got = append(got, name)
		}
		return got
	}
	addresses := []string{"", "", "", "", "", "", "kernel_func"}
	want := []string{"main", "main", "at::native::fill<float>", "", "", "", "kernel_func"}

	// The store does not wait for the server.
	received := add()
	before := s.ProfileEntries("cpu(count)")
	if got := names(before[0].Dictionary); !slices.Equal(got, addresses) {
		t.Errorf("first profile: names %q, want %q", got, addresses)
	}
	generation := s.Generation()

	// The stored profile gets the names when the symbols arrive.
	var after []ProfileEntry
	deadline := time.Now().Add(10 * time.Second)
	for {
		after = s.ProfileEntries("cpu(count)")
		if len(after) == 1 && slices.Equal(names(after[0].Dictionary), want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored profile: names %q, want %q", names(after[0].Dictionary), want)
		}
		time.Sleep(time.Millisecond)
	}
	// The views read dictionaries without a lock and keep profiles by ID.
	if got := names(before[0].Dictionary); !slices.Equal(got, addresses) {
		t.Errorf("the dictionary of a stored profile changed: names %q", got)
	}
	if got := names(received); !slices.Equal(got, addresses) {
		t.Errorf("the received dictionary changed: names %q", got)
	}
	if after[0].ID <= before[0].ID {
		t.Errorf("ID %d after %d, want a new ID", after[0].ID, before[0].ID)
	}
	if s.Generation() == generation {
		t.Error("the generation did not change")
	}
	if after[0].Size <= before[0].Size {
		t.Errorf("size %d after %d, want the size of the names added", after[0].Size, before[0].Size)
	}
	if got := s.Metrics().Bytes; got != after[0].Size {
		t.Errorf("store bytes = %d, want %d", got, after[0].Size)
	}

	// A profile that arrives after the symbols has the names at once.
	add()
	entries := s.ProfileEntries("cpu(count)")
	if len(entries) != 2 || entries[0].ID >= entries[1].ID {
		t.Fatalf("entries = %+v, want two in ascending order of ID", entries)
	}
	second := entries[1].Dictionary
	if got := names(second); !slices.Equal(got, want) {
		t.Errorf("second profile: names %q, want %q", got, want)
	}
	// Two locations in one function share the function.
	if a, b := second.LocationTable[1].Lines[0], second.LocationTable[2].Lines[0]; a.FunctionIndex != b.FunctionIndex {
		t.Errorf("function indices %d and %d, want the same", a.FunctionIndex, b.FunctionIndex)
	}
	if got, want := len(second.FunctionTable), 4; got != want {
		t.Errorf("%d functions, want %d", got, want)
	}
}

// The symbolizer copies a dictionary field by field.
func TestSymbolizerCopiesAllFields(t *testing.T) {
	if n := (&profilespb.ProfilesDictionary{}).ProtoReflect().Descriptor().Fields().Len(); n != 7 {
		t.Errorf("ProfilesDictionary has %d fields, nativeFrames copies 7", n)
	}
	if n := (&profilespb.Location{}).ProtoReflect().Descriptor().Fields().Len(); n != 4 {
		t.Errorf("Location has %d fields, nativeFrames copies 4", n)
	}
}

func TestSymbolizeEmptyTables(t *testing.T) {
	const buildID = "0123456789abcdef"
	symtab, strtab := symbolSections("main")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/buildid/"+buildID+"/section/.symtab" {
			w.Write(symtab)
		} else {
			w.Write(strtab)
		}
	}))
	defer srv.Close()

	s := New(time.Minute, time.Hour, 0, WithDebuginfod(srv.URL))
	defer s.Close()
	deadline := time.Now().Add(10 * time.Second)
	for s.symbolizer.client.Symbols(buildID) == nil {
		if time.Now().After(deadline) {
			t.Fatal("no symbols from the server")
		}
		time.Sleep(time.Millisecond)
	}

	// A dictionary without function table.
	dict := &profilespb.ProfilesDictionary{
		StringTable: []string{"", frameTypeKey, gnuBuildIDKey},
		AttributeTable: []*profilespb.KeyValueAndUnit{
			{},
			stringAttr(1, "native"),
			stringAttr(2, buildID),
		},
		MappingTable:  []*profilespb.Mapping{{}, {AttributeIndices: []int32{2}}},
		LocationTable: []*profilespb.Location{{}, {MappingIndex: 1, Address: 0x1000, AttributeIndices: []int32{1}}},
	}
	dict, pending := s.symbolizer.nativeFrames(dict)
	if pending {
		t.Error("pending with all symbols in the cache")
	}

	lines := dict.LocationTable[1].Lines
	if len(lines) != 1 || lines[0].FunctionIndex != 1 {
		t.Fatalf("lines = %v, want one line with function 1", lines)
	}
	if fn := dict.FunctionTable[1]; dict.StringTable[fn.NameStrindex] != "main" {
		t.Errorf("function name %q, want main", dict.StringTable[fn.NameStrindex])
	}
}
