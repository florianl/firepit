package store

import (
	"sync"

	"github.com/ianlancetaylor/demangle"
	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"
)

// The limit is 2^10 characters. Nested templates give names of some kilobytes.
const maxDemangledLen = 10

// The storage limit does not include the cache, thus the cache has its own.
const maxDemangleCacheBytes = 16 << 20

// demangler keeps the demangled names. Profilers send the same names in each
// request, and one C++ name takes microseconds to demangle.
type demangler struct {
	mu    sync.Mutex
	names map[string]string // mangled name → demangled name
	bytes int
}

// name returns the demangled form of a C++ or Rust name.
func (d *demangler) name(mangled string) string {
	// All mangled names start with an underscore.
	if len(mangled) < 2 || mangled[0] != '_' {
		return mangled
	}
	d.mu.Lock()
	name, ok := d.names[mangled]
	d.mu.Unlock()
	if ok {
		return name
	}

	// No parameters: the names of GPU kernels are long without them.
	name = demangle.Filter(mangled, demangle.NoParams, demangle.NoEnclosingParams,
		demangle.MaxLength(maxDemangledLen))
	// The demangler rejects other names quickly. They do not need the cache.
	if name == mangled {
		return name
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bytes > maxDemangleCacheBytes {
		clear(d.names)
		d.bytes = 0
	}
	if d.names == nil {
		d.names = make(map[string]string)
	}
	if _, ok := d.names[mangled]; !ok {
		d.names[mangled] = name
		d.bytes += len(mangled) + len(name)
	}
	return name
}

// functionNames demangles the function names of dict in its string table.
// The views then read demangled names without work for each request, and the
// store does not keep the mangled names.
func (d *demangler) functionNames(dict *profilespb.ProfilesDictionary) {
	st := dict.StringTable
	for _, fn := range dict.FunctionTable {
		if fn == nil || fn.NameStrindex <= 0 || int(fn.NameStrindex) >= len(st) {
			continue
		}
		st[fn.NameStrindex] = d.name(st[fn.NameStrindex])
	}
}
