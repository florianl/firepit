package debuginfod

import (
	"cmp"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"strings"
	"unsafe"
)

// The size of Elf64_Sym. The profilers send native frames only from 64-bit
// little-endian executables, and a section comes without the ELF header that
// gives the format.
const symSize = 24

const (
	sttFunc     = 2
	sttGNUIFunc = 10
	stbGlobal   = 1
	stbWeak     = 2
)

var errSymtab = errors.New("no ELF64 little-endian symbol table")

// Symbols holds the functions of one executable.
type Symbols struct {
	funcs []function // in ascending order of addr
	bytes int64
}

type function struct {
	addr, end uint64
	name      string
}

const functionBytes = int64(unsafe.Sizeof(function{}))

// Lookup returns the name of the function at the ELF virtual address addr, or
// "" if there is none.
func (s *Symbols) Lookup(addr uint64) string {
	i, found := slices.BinarySearchFunc(s.funcs, addr, func(f function, a uint64) int {
		return cmp.Compare(f.addr, a)
	})
	if !found {
		i--
	}
	if i < 0 || addr >= s.funcs[i].end {
		return ""
	}
	return s.funcs[i].name
}

// parseSymtab reads the functions from the content of the .symtab and .strtab
// sections.
func parseSymtab(symtab, strtab []byte) (*Symbols, error) {
	// The first symbol is all zero. This rejects the tables of other formats.
	if len(symtab) < symSize || len(symtab)%symSize != 0 ||
		slices.ContainsFunc(symtab[:symSize], func(b byte) bool { return b != 0 }) {
		return nil, errSymtab
	}

	// One string for all names, the store makes its own copies.
	strs := string(strtab)
	type candidate struct {
		function
		rank int // a low rank wins if functions have the same address
	}
	var found []candidate
	for sym := symtab[symSize:]; len(sym) > 0; sym = sym[symSize:] {
		info := sym[4]
		if typ := info & 0xf; typ != sttFunc && typ != sttGNUIFunc {
			continue
		}
		// Section 0 means the function is in a different executable.
		if binary.LittleEndian.Uint16(sym[6:]) == 0 {
			continue
		}
		nameOff := binary.LittleEndian.Uint32(sym[0:])
		if uint64(nameOff) >= uint64(len(strs)) {
			continue
		}
		name := strs[nameOff:]
		if end := strings.IndexByte(name, 0); end >= 0 {
			name = name[:end]
		}
		// A symbol version is not a part of the function name.
		name, _, _ = strings.Cut(name, "@")
		if name == "" {
			continue
		}

		addr := binary.LittleEndian.Uint64(sym[8:])
		end := addr + binary.LittleEndian.Uint64(sym[16:])
		if end < addr {
			end = math.MaxUint64
		}
		rank := 2
		switch info >> 4 {
		case stbGlobal:
			rank = 0
		case stbWeak:
			rank = 1
		}
		found = append(found, candidate{function{addr: addr, end: end, name: name}, rank})
	}

	// Some functions have more than one name. Keep the name that a person most
	// likely knows: the exported one, then the short one.
	slices.SortFunc(found, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.addr, b.addr), cmp.Compare(a.rank, b.rank),
			cmp.Compare(len(a.name), len(b.name)), strings.Compare(a.name, b.name))
	})
	found = slices.CompactFunc(found, func(a, b candidate) bool { return a.addr == b.addr })
	funcs := make([]function, len(found))
	for i, c := range found {
		funcs[i] = c.function
	}

	// Assembly functions can have no size. They then end at the next function.
	for i := range funcs {
		if funcs[i].end != funcs[i].addr {
			continue
		}
		funcs[i].end = funcs[i].addr + 1
		if i+1 < len(funcs) {
			funcs[i].end = funcs[i+1].addr
		}
	}

	return &Symbols{
		funcs: funcs,
		bytes: int64(len(funcs))*functionBytes + int64(len(strs)),
	}, nil
}
