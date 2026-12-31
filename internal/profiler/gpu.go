package profiler

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"

	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"

	"github.com/florianl/firepit/internal/store"
)

// The name of a profile of GPU work is gpu_<kind>_<measure>, for example
// gpu_kernel_time. The leaf frame of each stack is the GPU work.
const gpuProfilePrefix = "gpu_"

const (
	gpuGridKey   = "cuda.grid"
	gpuBlockKey  = "cuda.block"
	gpuSourceKey = "cuda.memory.src"
	gpuDestKey   = "cuda.memory.dst"
)

// A GPU kernel that gets its dimensions from the data has many of them.
const maxGPUShapes = 8

// The profile does not limit the values of the attributes.
const maxGPURoutes = 8

type gpuMeasure int

const (
	gpuTime gpuMeasure = iota
	gpuBytes
	gpuCalls
)

type GPUFlamegraph struct {
	Root *GPUNode `json:"root"`
}

type GPUNode struct {
	Name      string `json:"name"`
	Filename  string `json:"filename,omitempty"`
	FrameType string `json:"frametype,omitempty"`
	// The GPU time of the stacks through the frame, in nanoseconds. It is 0 if
	// the stacks have only bytes.
	Value int64 `json:"value"`
	// Set if stacks end in the frame.
	Work        *GPUWork            `json:"work,omitempty"`
	Children    []*GPUNode          `json:"children,omitempty"`
	childrenMap map[string]*GPUNode `json:"-"`
	bytes       int64               `json:"-"`
}

type GPUWork struct {
	// From the name of the profile, for example "kernel".
	Kind string `json:"kind"`
	// The name without template arguments. Empty if it is the name of the frame.
	Base string `json:"base,omitempty"`
	// Nanoseconds.
	Time  int64 `json:"time"`
	Bytes int64 `json:"bytes,omitempty"`
	Calls int64 `json:"calls,omitempty"`
	// The launch dimensions with the most time.
	Shapes      []GPUShape             `json:"shapes,omitempty"`
	OtherShapes int                    `json:"otherShapes,omitempty"`
	shapes      map[gpuShape]*GPUShape `json:"-"`
	// The routes with the most bytes.
	Routes      []GPURoute             `json:"routes,omitempty"`
	OtherRoutes int                    `json:"otherRoutes,omitempty"`
	routes      map[gpuRoute]*GPURoute `json:"-"`
}

type GPUShape struct {
	Grid  string `json:"grid"`
	Block string `json:"block"`
	Time  int64  `json:"time"`
	Calls int64  `json:"calls,omitempty"`
}

type gpuShape struct {
	grid, block string
}

// GPURoute is the types of memory that copy operations read from and wrote
// to.
type GPURoute struct {
	Src   string `json:"src"`
	Dst   string `json:"dst"`
	Bytes int64  `json:"bytes"`
	// Nanoseconds.
	Time  int64 `json:"time"`
	Calls int64 `json:"calls,omitempty"`
}

type gpuRoute struct {
	src, dst string
}

// The unit gives the measure. The kind of "gpu_kernel_time(nanoseconds)" is
// "kernel".
func parseGPUSampleType(sampleType string) (kind string, measure gpuMeasure, ok bool) {
	name, unit, _ := strings.Cut(strings.TrimSuffix(sampleType, ")"), "(")
	rest, ok := strings.CutPrefix(name, gpuProfilePrefix)
	if !ok {
		return "", 0, false
	}
	// gpu_launches has no kind. Its stacks do not have the GPU work as leaf
	// frame.
	i := strings.LastIndexByte(rest, '_')
	if i <= 0 {
		return "", 0, false
	}
	switch unit {
	case "nanoseconds":
		measure = gpuTime
	case "bytes":
		measure = gpuBytes
	case "count":
		measure = gpuCalls
	default:
		return "", 0, false
	}
	return rest[:i], measure, true
}

func IsGPUProfile(sampleType string) bool {
	_, _, ok := parseGPUSampleType(sampleType)
	return ok
}

// ToGPUFlamegraph merges the GPU profiles, which have their sample type as
// key. Work without GPU time and without bytes is not in the result.
func ToGPUFlamegraph(profiles map[string][]store.ProfileEntry) *GPUFlamegraph {
	b := gpuBuilder{root: &GPUNode{Name: "root"}}

	resolver := stackResolverPool.Get().(*stackResolver)
	// The sort makes the result the same for each call.
	for _, sampleType := range slices.Sorted(maps.Keys(profiles)) {
		kind, measure, ok := parseGPUSampleType(sampleType)
		if !ok {
			continue
		}
		for _, entry := range profiles[sampleType] {
			if entry.Profile == nil || entry.Dictionary == nil {
				continue
			}
			resolver.use(entry.Dictionary)
			b.addProfile(entry.Profile, resolver, kind, measure)
		}
	}
	resolver.release()
	stackResolverPool.Put(resolver)

	b.root.pruneAndSort()
	return &GPUFlamegraph{Root: b.root}
}

type gpuBuilder struct {
	root *GPUNode
}

// Operators with angle brackets. The longer ones are first because "<" also
// starts "<<".
var angleOperators = []string{"<=>", "<<=", ">>=", "->*", "<<", ">>", "<=", ">=", "->", "<", ">"}

func isNameByte(c byte) bool {
	return c == '_' || c >= 0x80 || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// templateBase returns the demangled C++ name without its template arguments.
// The store keeps only one name for each function, thus the base name comes
// from the text of that name.
func templateBase(name string) string {
	if strings.IndexByte(name, '<') < 0 {
		return name
	}
	var b strings.Builder
	// More than 0 in template arguments. The result does not get them.
	depth := 0
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == 'o' && strings.HasPrefix(name[i:], "operator") && (i == 0 || !isNameByte(name[i-1])) {
			// The brackets of an operator are not template arguments.
			end := i + len("operator")
			for _, op := range angleOperators {
				if strings.HasPrefix(name[end:], op) {
					end += len(op)
					break
				}
			}
			if depth == 0 {
				b.WriteString(name[i:end])
				// A space separates operator< from its arguments.
				rest := strings.TrimPrefix(name[end:], " ")
				if strings.HasPrefix(rest, "<") {
					depth = 1
					end = len(name) - len(rest) + 1
				}
			}
			i = end - 1
			continue
		}
		switch {
		case depth > 0:
			if c == '<' {
				depth++
			} else if c == '>' && name[i-1] != '-' {
				// "->" does not close the arguments.
				depth--
			}
		// Other brackets are part of the name, for example <lambda>.
		case c == '<' && i > 0 && (isNameByte(name[i-1]) || name[i-1] == ')' || name[i-1] == ']'):
			depth = 1
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (b *gpuBuilder) addProfile(profile *profilespb.Profile, resolver *stackResolver, kind string, measure gpuMeasure) {
	for _, sample := range profile.Samples {
		if sample == nil {
			continue
		}
		value := sampleTotal(sample)
		if value <= 0 {
			continue
		}
		stack := resolver.resolveStack(sample.StackIndex)
		if len(stack) == 0 {
			continue
		}

		node := b.root
		node.add(measure, value)
		for _, frame := range stack {
			node = node.child(frame.Name, frame)
			node.add(measure, value)
		}

		work := node.Work
		if work == nil {
			work = &GPUWork{Kind: kind}
			if base := templateBase(node.Name); base != node.Name {
				work.Base = base
			}
			node.Work = work
		}
		shape, route := sampleWorkAttrs(resolver.dict, sample)
		s, r := work.shape(shape), work.route(route)
		switch measure {
		case gpuTime:
			work.Time = addSaturated(work.Time, value)
			if s != nil {
				s.Time = addSaturated(s.Time, value)
			}
			if r != nil {
				r.Time = addSaturated(r.Time, value)
			}
		case gpuBytes:
			work.Bytes = addSaturated(work.Bytes, value)
			if r != nil {
				r.Bytes = addSaturated(r.Bytes, value)
			}
		case gpuCalls:
			work.Calls = addSaturated(work.Calls, value)
			if s != nil {
				s.Calls = addSaturated(s.Calls, value)
			}
			if r != nil {
				r.Calls = addSaturated(r.Calls, value)
			}
		}
	}
}

func (w *GPUWork) shape(key gpuShape) *GPUShape {
	if key == (gpuShape{}) {
		return nil
	}
	s := w.shapes[key]
	if s == nil {
		if w.shapes == nil {
			w.shapes = make(map[gpuShape]*GPUShape)
		}
		s = &GPUShape{Grid: key.grid, Block: key.block}
		w.shapes[key] = s
	}
	return s
}

func (w *GPUWork) route(key gpuRoute) *GPURoute {
	if key == (gpuRoute{}) {
		return nil
	}
	r := w.routes[key]
	if r == nil {
		if w.routes == nil {
			w.routes = make(map[gpuRoute]*GPURoute)
		}
		r = &GPURoute{Src: key.src, Dst: key.dst}
		w.routes[key] = r
	}
	return r
}

// OTLP permits one value for each timestamp. Without values, each timestamp
// counts as one.
func sampleTotal(sample *profilespb.Sample) int64 {
	if len(sample.Values) == 0 {
		return int64(len(sample.TimestampsUnixNano))
	}
	var total int64
	for _, v := range sample.Values {
		if v > 0 {
			total = addSaturated(total, v)
		}
	}
	return total
}

// b must not be negative.
func addSaturated(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func sampleWorkAttrs(dict *profilespb.ProfilesDictionary, sample *profilespb.Sample) (gpuShape, gpuRoute) {
	var shape gpuShape
	var route gpuRoute
	for _, idx := range sample.AttributeIndices {
		attr := store.Lookup(dict.AttributeTable, idx)
		if attr == nil || attr.Value == nil {
			continue
		}
		switch store.Lookup(dict.StringTable, attr.KeyStrindex) {
		case gpuGridKey:
			shape.grid = store.ResolveValue(dict.StringTable, attr.Value)
		case gpuBlockKey:
			shape.block = store.ResolveValue(dict.StringTable, attr.Value)
		case gpuSourceKey:
			route.src = store.ResolveValue(dict.StringTable, attr.Value)
		case gpuDestKey:
			route.dst = store.ResolveValue(dict.StringTable, attr.Value)
		}
	}
	return shape, route
}

func (n *GPUNode) child(name string, frame FrameInfo) *GPUNode {
	if n.childrenMap != nil {
		if c := n.childrenMap[name]; c != nil {
			return c
		}
	} else {
		for _, c := range n.Children {
			if c.Name == name {
				return c
			}
		}
	}

	c := &GPUNode{Name: name, Filename: frame.Filename, FrameType: frame.FrameType}
	n.Children = append(n.Children, c)
	if n.childrenMap != nil {
		n.childrenMap[name] = c
	} else if len(n.Children) > childrenMapThreshold {
		n.childrenMap = make(map[string]*GPUNode, 2*len(n.Children))
		for _, sibling := range n.Children {
			n.childrenMap[sibling.Name] = sibling
		}
	}
	return c
}

func (n *GPUNode) add(measure gpuMeasure, value int64) {
	switch measure {
	case gpuTime:
		n.Value = addSaturated(n.Value, value)
	case gpuBytes:
		n.bytes = addSaturated(n.bytes, value)
	}
}

func (n *GPUNode) pruneAndSort() {
	n.childrenMap = nil
	n.Children = slices.DeleteFunc(n.Children, func(c *GPUNode) bool { return c.Value == 0 && c.bytes == 0 })
	slices.SortFunc(n.Children, func(a, b *GPUNode) int {
		return cmp.Or(cmp.Compare(b.Value, a.Value), strings.Compare(a.Name, b.Name))
	})
	for _, c := range n.Children {
		c.pruneAndSort()
	}

	if n.Work == nil {
		return
	}
	// Only calls ended in this frame.
	if n.Work.Time == 0 && n.Work.Bytes == 0 {
		n.Work = nil
		return
	}
	n.Work.limitShapes()
	n.Work.limitRoutes()
}

func (w *GPUWork) limitShapes() {
	if len(w.shapes) == 0 {
		return
	}
	w.Shapes = make([]GPUShape, 0, len(w.shapes))
	for _, shape := range w.shapes {
		w.Shapes = append(w.Shapes, *shape)
	}
	w.shapes = nil
	slices.SortFunc(w.Shapes, func(a, b GPUShape) int {
		return cmp.Or(cmp.Compare(b.Time, a.Time), strings.Compare(a.Grid, b.Grid),
			strings.Compare(a.Block, b.Block))
	})
	if len(w.Shapes) > maxGPUShapes {
		w.OtherShapes = len(w.Shapes) - maxGPUShapes
		w.Shapes = w.Shapes[:maxGPUShapes]
	}
}

func (w *GPUWork) limitRoutes() {
	if len(w.routes) == 0 {
		return
	}
	w.Routes = make([]GPURoute, 0, len(w.routes))
	for _, route := range w.routes {
		w.Routes = append(w.Routes, *route)
	}
	w.routes = nil
	slices.SortFunc(w.Routes, func(a, b GPURoute) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(b.Time, a.Time),
			strings.Compare(a.Src, b.Src), strings.Compare(a.Dst, b.Dst))
	})
	if len(w.Routes) > maxGPURoutes {
		w.OtherRoutes = len(w.Routes) - maxGPURoutes
		w.Routes = w.Routes[:maxGPURoutes]
	}
}
