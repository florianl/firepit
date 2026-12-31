package store

import (
	"slices"
	"testing"
	"time"

	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"
)

func TestAddDemanglesFunctionNames(t *testing.T) {
	const (
		cpp  = "_ZN2at6native4fillIfEEvT_"
		rust = "_RNvCs4fqI2P2rA04_7mycrate3foo"
	)
	table := []string{"", "cpu", "count", cpp, "main.run", rust, cpp + ".data"}

	tests := []struct {
		name string
		opts []Option
		want []string
	}{
		// Only the names of functions change.
		{"default", nil, []string{"", "cpu", "count", "at::native::fill<float>", "main.run", "mycrate::foo", cpp + ".data"}},
		{"disabled", []Option{WithoutDemangle()}, table},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(time.Minute, time.Hour, 0, tt.opts...)
			defer s.Close()

			dict := &profilespb.ProfilesDictionary{
				StringTable: slices.Clone(table),
				FunctionTable: []*profilespb.Function{
					{},
					{NameStrindex: 3},
					{NameStrindex: 4},
					{NameStrindex: 5},
					nil,
					// The same name again and indices that are not in the table.
					{NameStrindex: 3},
					{NameStrindex: 99},
					{NameStrindex: -1},
				},
			}
			s.Add([]*profilespb.ResourceProfiles{{
				ScopeProfiles: []*profilespb.ScopeProfiles{{Profiles: []*profilespb.Profile{{
					SampleType: &profilespb.ValueType{TypeStrindex: 1, UnitStrindex: 2},
				}}}},
			}}, dict)

			entries := s.ProfileEntries("cpu(count)")
			if len(entries) != 1 {
				t.Fatalf("got %d entries, want 1", len(entries))
			}
			if got := entries[0].Dictionary.StringTable; !slices.Equal(got, tt.want) {
				t.Errorf("string table = %q, want %q", got, tt.want)
			}
		})
	}
}
