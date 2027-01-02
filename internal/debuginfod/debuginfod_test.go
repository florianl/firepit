package debuginfod

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const (
	local  = 0
	global = 1
	weak   = 2
)

type testSym struct {
	name       string
	addr, size uint64
	typ, bind  byte
	undefined  bool
}

// sections returns the .symtab and .strtab content for syms.
func sections(syms ...testSym) (symtab, strtab []byte) {
	symtab = make([]byte, symSize)
	strtab = []byte{0}
	for _, s := range syms {
		sym := make([]byte, symSize)
		binary.LittleEndian.PutUint32(sym[0:], uint32(len(strtab)))
		sym[4] = s.bind<<4 | s.typ
		if !s.undefined {
			binary.LittleEndian.PutUint16(sym[6:], 1)
		}
		binary.LittleEndian.PutUint64(sym[8:], s.addr)
		binary.LittleEndian.PutUint64(sym[16:], s.size)
		symtab = append(symtab, sym...)
		strtab = append(append(strtab, s.name...), 0)
	}
	return symtab, strtab
}

func TestSymbolsLookup(t *testing.T) {
	symtab, strtab := sections(
		testSym{name: "main", addr: 0x1000, size: 0x100, typ: sttFunc, bind: global},
		// A gap, then three names for one function.
		testSym{name: "__libc_malloc", addr: 0x2000, size: 0x80, typ: sttFunc, bind: global},
		testSym{name: "malloc@@GLIBC_2.2.5", addr: 0x2000, size: 0x80, typ: sttFunc, bind: global},
		testSym{name: "a", addr: 0x2000, size: 0x80, typ: sttFunc, bind: local},
		// No size: the function ends at the next one.
		testSym{name: "asm_start", addr: 0x3000, typ: sttFunc, bind: local},
		testSym{name: "resolver", addr: 0x3040, size: 0x10, typ: sttGNUIFunc, bind: weak},
		// Not functions of this executable.
		testSym{name: "object", addr: 0x1010, size: 8, typ: 1, bind: global},
		testSym{name: "imported", addr: 0x1020, size: 8, typ: sttFunc, bind: global, undefined: true},
	)
	syms, err := parseSymtab(symtab, strtab)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		addr uint64
		want string
	}{
		{0xfff, ""},
		{0x1000, "main"},
		{0x1010, "main"},
		{0x10ff, "main"},
		{0x1100, ""},
		{0x2000, "malloc"},
		{0x207f, "malloc"},
		{0x3000, "asm_start"},
		{0x303f, "asm_start"},
		{0x3040, "resolver"},
		{0x3050, ""},
	}
	for _, tt := range tests {
		if got := syms.Lookup(tt.addr); got != tt.want {
			t.Errorf("Lookup(%#x) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

func TestParseSymtabRejectsOtherFormats(t *testing.T) {
	symtab, strtab := sections(testSym{name: "main", addr: 0x1000, size: 1, typ: sttFunc})
	for name, data := range map[string][]byte{
		"empty":         nil,
		"partial entry": symtab[:len(symtab)-1],
		// An ELF32 table has 16 byte entries, thus the first 24 bytes are not zero.
		"first entry not zero": symtab[8:][:symSize],
	} {
		if _, err := parseSymtab(data, strtab); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// waitSymbols returns the symbols of buildID when the client has them.
func waitSymbols(t *testing.T, c *Client, buildID string) *Symbols {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if syms := c.Symbols(buildID); syms != nil {
			return syms
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("no symbols for %s", buildID)
	return nil
}

func TestClient(t *testing.T) {
	const known, unknown = "00aabbccddeeff11", "ffeeddccbbaa0099"
	symtab, strtab := sections(testSym{name: "main", addr: 0x1000, size: 0x100, typ: sttFunc, bind: global})

	// Like a server that gets its files from other servers, this server gives
	// the sections only after a request for the debug information.
	var requests atomic.Int64
	var hasFile atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/buildid/" + known + "/debuginfo":
			hasFile.Store(true)
			w.Write(make([]byte, 1<<20))
		case "/buildid/" + known + "/section/.symtab", "/buildid/" + known + "/section/.strtab":
			if !hasFile.Load() {
				http.Error(w, "upstream debuginfod query failed", http.StatusServiceUnavailable)
				return
			}
			if r.URL.Path == "/buildid/"+known+"/section/.symtab" {
				w.Write(symtab)
			} else {
				w.Write(strtab)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL + "/")
	defer c.Close()

	if syms := c.Symbols(known); syms != nil {
		t.Fatal("the first call must not wait for the server")
	}
	if got := waitSymbols(t, c, known).Lookup(0x1000); got != "main" {
		t.Errorf("Lookup = %q, want main", got)
	}
	if n := requests.Load(); n != 3 {
		t.Errorf("%d requests for a known build ID, want 3", n)
	}

	// The client does not repeat a request that the server cannot answer.
	c.Symbols(unknown)
	deadline := time.Now().Add(10 * time.Second)
	for c.Metrics().NotFound == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	for range 10 {
		if c.Symbols(unknown) != nil {
			t.Fatal("symbols for an unknown build ID")
		}
		time.Sleep(time.Millisecond)
	}
	if n := requests.Load(); n != 4 {
		t.Errorf("%d requests in total, want 4", n)
	}

	// A build ID from a profile must not change the path of the request.
	for _, id := range []string{"", "a", "abc", "../../etc", "AABB", "aabb/../cc", "aabb?x=1"} {
		if c.Symbols(id) != nil {
			t.Errorf("symbols for the invalid build ID %q", id)
		}
	}
	time.Sleep(10 * time.Millisecond)
	if n := requests.Load(); n != 4 {
		t.Errorf("%d requests after invalid build IDs, want 4", n)
	}

	m := c.Metrics()
	if m.Found != 1 || m.NotFound != 1 || m.Failed != 0 || m.CacheBytes <= 0 {
		t.Errorf("metrics = %+v, want 1 found and 1 not found", m)
	}
}

func TestClientGetsPastStoredError(t *testing.T) {
	const buildID = "00aabbccddeeff11"
	symtab, strtab := sections(testSym{name: "main", addr: 0x1000, size: 0x100, typ: sttFunc, bind: global})

	// The cache of this server has an old error for each URL.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cache-Control") != "no-cache" {
			http.Error(w, "upstream debuginfod query failed", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/buildid/" + buildID + "/section/.symtab":
			w.Write(symtab)
		case "/buildid/" + buildID + "/section/.strtab":
			w.Write(strtab)
		}
	}))
	defer srv.Close()

	c := New(srv.URL)
	defer c.Close()
	c.Symbols(buildID)
	if got := waitSymbols(t, c, buildID).Lookup(0x1000); got != "main" {
		t.Errorf("Lookup = %q, want main", got)
	}
}
