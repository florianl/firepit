package profiler

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/ianlancetaylor/demangle"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	profilespb "go.opentelemetry.io/proto/otlp/profiles/v1development"

	"github.com/florianl/firepit/internal/store"
)

// Two instances of one PyTorch kernel template, as the store demangles them.
const (
	fillKernel    = "_ZN2at6native29vectorized_elementwise_kernelILi4ENS0_11FillFunctorIfEESt5arrayIPcLm1EEEEviT0_T1_"
	fillKernelSrc = "at::native::vectorized_elementwise_kernel<4, at::native::FillFunctor<float>, std::array<char*, 1ul> >"
	absKernelSrc  = "at::native::vectorized_elementwise_kernel<4, at::native::AbsFunctor<float>, std::array<char*, 2ul> >"
	kernelBase    = "at::native::vectorized_elementwise_kernel"
)

type gpuFixture struct {
	dict      *profilespb.ProfilesDictionary
	strings   map[string]int32
	locations map[string]int32
	attrs     map[[2]string]int32
}

func newGPUFixture() *gpuFixture {
	return &gpuFixture{
		// OTLP: index 0 of each table is the zero value.
		dict: &profilespb.ProfilesDictionary{
			StringTable:    []string{""},
			AttributeTable: []*profilespb.KeyValueAndUnit{{}},
			FunctionTable:  []*profilespb.Function{{}},
			LocationTable:  []*profilespb.Location{{}},
			StackTable:     []*profilespb.Stack{{}},
		},
		strings:   map[string]int32{"": 0},
		locations: make(map[string]int32),
		attrs:     make(map[[2]string]int32),
	}
}

func (f *gpuFixture) str(s string) int32 {
	idx, ok := f.strings[s]
	if !ok {
		idx = int32(len(f.dict.StringTable))
		f.dict.StringTable = append(f.dict.StringTable, s)
		f.strings[s] = idx
	}
	return idx
}

func (f *gpuFixture) attr(key, value string) int32 {
	idx, ok := f.attrs[[2]string{key, value}]
	if !ok {
		idx = int32(len(f.dict.AttributeTable))
		f.dict.AttributeTable = append(f.dict.AttributeTable, &profilespb.KeyValueAndUnit{
			KeyStrindex: f.str(key),
			Value:       &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}},
		})
		f.attrs[[2]string{key, value}] = idx
	}
	return idx
}

// frame is "name@frametype".
func (f *gpuFixture) location(frame string) int32 {
	idx, ok := f.locations[frame]
	if !ok {
		name, frameType, _ := strings.Cut(frame, "@")
		f.dict.FunctionTable = append(f.dict.FunctionTable, &profilespb.Function{NameStrindex: f.str(name)})
		idx = int32(len(f.dict.LocationTable))
		f.dict.LocationTable = append(f.dict.LocationTable, &profilespb.Location{
			Lines:            []*profilespb.Line{{FunctionIndex: int32(len(f.dict.FunctionTable) - 1)}},
			AttributeIndices: []int32{f.attr("profile.frame.type", frameType)},
		})
		f.locations[frame] = idx
	}
	return idx
}

// frames: leaf first.
func (f *gpuFixture) sample(value int64, frames ...string) *profilespb.Sample {
	stack := &profilespb.Stack{}
	for _, frame := range frames {
		stack.LocationIndices = append(stack.LocationIndices, f.location(frame))
	}
	f.dict.StackTable = append(f.dict.StackTable, stack)
	return &profilespb.Sample{StackIndex: int32(len(f.dict.StackTable) - 1), Values: []int64{value}}
}

func (f *gpuFixture) shaped(sample *profilespb.Sample, grid, block string) *profilespb.Sample {
	sample.AttributeIndices = append(sample.AttributeIndices,
		f.attr("hw.type", "gpu"), f.attr(gpuGridKey, grid), f.attr(gpuBlockKey, block))
	return sample
}

func (f *gpuFixture) routed(sample *profilespb.Sample, src, dst string) *profilespb.Sample {
	sample.AttributeIndices = append(sample.AttributeIndices,
		f.attr("hw.type", "gpu"), f.attr(gpuSourceKey, src), f.attr(gpuDestKey, dst))
	return sample
}

func (f *gpuFixture) entries(samples ...*profilespb.Sample) []store.ProfileEntry {
	return []store.ProfileEntry{{Profile: &profilespb.Profile{Samples: samples}, Dictionary: f.dict}}
}

func gpuNodeAt(root *GPUNode, names ...string) *GPUNode {
	node := root
	for _, name := range names {
		var next *GPUNode
		for _, c := range node.Children {
			if c.Name == name {
				next = c
			}
		}
		if next == nil {
			return nil
		}
		node = next
	}
	return node
}

func gpuChildNames(n *GPUNode) []string {
	names := make([]string, len(n.Children))
	for i, c := range n.Children {
		names[i] = c.Name
	}
	return names
}

func TestParseGPUSampleType(t *testing.T) {
	tests := []struct {
		sampleType string
		kind       string
		measure    gpuMeasure
		ok         bool
	}{
		{"gpu_kernel_time(nanoseconds)", "kernel", gpuTime, true},
		{"gpu_mem_bytes(bytes)", "mem", gpuBytes, true},
		{"gpu_kernel_calls(count)", "kernel", gpuCalls, true},
		// No kind: the stack has no GPU work.
		{"gpu_launches(count)", "", 0, false},
		{"gpu__time(nanoseconds)", "", 0, false},
		{"gpu_kernel_time", "", 0, false},
		{"gpu_kernel_time(milliseconds)", "", 0, false},
		{"samples(count)", "", 0, false},
		{"", "", 0, false},
	}
	for _, tt := range tests {
		kind, measure, ok := parseGPUSampleType(tt.sampleType)
		if kind != tt.kind || measure != tt.measure || ok != tt.ok {
			t.Errorf("parseGPUSampleType(%q) = %q, %d, %v, want %q, %d, %v",
				tt.sampleType, kind, measure, ok, tt.kind, tt.measure, tt.ok)
		}
		if got := IsGPUProfile(tt.sampleType); got != tt.ok {
			t.Errorf("IsGPUProfile(%q) = %v, want %v", tt.sampleType, got, tt.ok)
		}
	}
}

func gpuProfiles() map[string][]store.ProfileEntry {
	f := newGPUFixture()
	fill := []string{fillKernelSrc + "@cuda", "range:aten::fill_@cuda", "forward@cpython", "train@cpython"}
	abs := []string{absKernelSrc + "@cuda", "range:aten::abs@cuda", "forward@cpython", "train@cpython"}
	sgemm := []string{"sgemm@cuda", "cublasSgemm@native", "backward@cpython", "train@cpython"}
	copyStack := []string{"memcpy:HtoD@cuda", "to_device@cpython", "train@cpython"}

	return map[string][]store.ProfileEntry{
		"gpu_kernel_time(nanoseconds)": f.entries(
			f.shaped(f.sample(300, fill...), "4x1x1", "64x1x1"),
			f.shaped(f.sample(100, fill...), "8x1x1", "64x1x1"),
			f.sample(200, abs...),
			f.sample(50, sgemm...),
		),
		"gpu_kernel_calls(count)": f.entries(f.shaped(f.sample(30, fill...), "4x1x1", "64x1x1")),
		"gpu_mem_time(nanoseconds)": f.entries(
			f.routed(f.sample(300, copyStack...), "pageable", "device"),
			f.routed(f.sample(100, copyStack...), "pinned", "device"),
		),
		"gpu_mem_bytes(bytes)": f.entries(
			f.routed(f.sample(2000, copyStack...), "pageable", "device"),
			f.routed(f.sample(6000, copyStack...), "pinned", "device"),
			f.sample(16, "memset@cuda", "train@cpython"),
		),
		"gpu_mem_calls(count)":   f.entries(f.routed(f.sample(4, copyStack...), "pinned", "device")),
		"gpu_alloc_bytes(bytes)": f.entries(f.sample(1024, "alloc:device@cuda", "cudaMalloc@native", "train@cpython")),
		// Only calls: not in the result.
		"gpu_sync_calls(count)":          f.entries(f.sample(5, "sync:stream@cuda", "log@cpython", "train@cpython")),
		"gpu_overhead_time(nanoseconds)": f.entries(f.sample(10, "overhead:cupti_buffer_flush@cuda")),
		"gpu_launches(count)":            f.entries(f.sample(7, "forward@cpython", "train@cpython")),
		"samples(count)":                 f.entries(f.sample(9, "idle@native")),
	}
}

func TestToGPUFlamegraph(t *testing.T) {
	root := ToGPUFlamegraph(gpuProfiles()).Root

	if root.Name != "root" || root.Value != 1060 {
		t.Fatalf("root = %q with %d ns, want root with 1060 ns", root.Name, root.Value)
	}
	// The order is by time, then by name. Other profiles are not in the result.
	tests := []struct {
		path     []string
		value    int64
		children []string
	}{
		{nil, 1060, []string{"train", "overhead:cupti_buffer_flush"}},
		{[]string{"train"}, 1050, []string{"forward", "to_device", "backward", "cudaMalloc", "memset"}},
		{[]string{"train", "cudaMalloc"}, 0, []string{"alloc:device"}},
		{[]string{"train", "forward"}, 600, []string{"range:aten::fill_", "range:aten::abs"}},
		{[]string{"train", "forward", "range:aten::fill_"}, 400, []string{fillKernelSrc}},
		{[]string{"train", "backward", "cublasSgemm"}, 50, []string{"sgemm"}},
	}
	for _, tt := range tests {
		node := gpuNodeAt(root, tt.path...)
		if node == nil {
			t.Fatalf("no node at %q", tt.path)
		}
		if node.Value != tt.value {
			t.Errorf("%q: value = %d, want %d", tt.path, node.Value, tt.value)
		}
		if got := gpuChildNames(node); !reflect.DeepEqual(got, tt.children) {
			t.Errorf("%q: children = %q, want %q", tt.path, got, tt.children)
		}
		if node.Work != nil {
			t.Errorf("%q: frame of the call has work %+v", tt.path, node.Work)
		}
	}

	works := []struct {
		path []string
		want GPUWork
	}{
		{
			[]string{"train", "forward", "range:aten::fill_", fillKernelSrc},
			GPUWork{
				Kind: "kernel", Base: kernelBase, Time: 400, Calls: 30,
				Shapes: []GPUShape{{"4x1x1", "64x1x1", 300, 30}, {"8x1x1", "64x1x1", 100, 0}},
			},
		},
		{
			[]string{"train", "forward", "range:aten::abs", absKernelSrc},
			GPUWork{Kind: "kernel", Base: kernelBase, Time: 200},
		},
		{[]string{"train", "backward", "cublasSgemm", "sgemm"}, GPUWork{Kind: "kernel", Time: 50}},
		{
			[]string{"train", "to_device", "memcpy:HtoD"},
			GPUWork{
				Kind: "mem", Time: 400, Bytes: 8000, Calls: 4,
				Routes: []GPURoute{{"pinned", "device", 6000, 100, 4}, {"pageable", "device", 2000, 300, 0}},
			},
		},
		{[]string{"overhead:cupti_buffer_flush"}, GPUWork{Kind: "overhead", Time: 10}},
		{[]string{"train", "cudaMalloc", "alloc:device"}, GPUWork{Kind: "alloc", Bytes: 1024}},
		{[]string{"train", "memset"}, GPUWork{Kind: "mem", Bytes: 16}},
	}
	for _, tt := range works {
		node := gpuNodeAt(root, tt.path...)
		if node == nil || node.Work == nil {
			t.Fatalf("no work at %q", tt.path)
		}
		if !reflect.DeepEqual(*node.Work, tt.want) {
			t.Errorf("%q: work = %+v, want %+v", tt.path, *node.Work, tt.want)
		}
		if node.FrameType != "cuda" || len(node.Children) != 0 {
			t.Errorf("%q: frame type %q with %d children, want a cuda leaf",
				tt.path, node.FrameType, len(node.Children))
		}
	}

	encoded, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"work":{"kind":"mem","time":400,"bytes":8000,"calls":4,"routes":[{"src":"pinned","dst":"device","bytes":6000,"time":100,"calls":4},`,
		`"work":{"kind":"alloc","time":0,"bytes":1024}`,
		`"base":"` + kernelBase + `"`,
		`"shapes":[{"grid":"4x1x1","block":"64x1x1","time":300,"calls":30},`,
	} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("JSON lacks %s:\n%s", want, encoded)
		}
	}
}

func TestToGPUFlamegraphKeepsMangledNames(t *testing.T) {
	f := newGPUFixture()
	root := ToGPUFlamegraph(map[string][]store.ProfileEntry{
		"gpu_kernel_time(nanoseconds)": f.entries(f.sample(1, fillKernel+"@cuda")),
	}).Root

	node := gpuNodeAt(root, fillKernel)
	if node == nil || node.Work == nil {
		t.Fatalf("no work named %s", fillKernel)
	}
	if node.Work.Base != "" {
		t.Errorf("base = %q, want none", node.Work.Base)
	}
}

func TestTemplateBase(t *testing.T) {
	for _, tt := range []struct{ name, want string }{
		{"sgemm", "sgemm"},
		{fillKernel, fillKernel},
		{fillKernelSrc, kernelBase},
		{"A<int>::B<std::pair<int, long> >::run<4>", "A::B::run"},
		{"A::operator< <int>", "A::operator<"},
		{"A::operator<< <int>", "A::operator<<"},
		{"A::operator<=><int>", "A::operator<=>"},
		{"A::operator-><int>", "A::operator->"},
		{"A<int>::operator()<float>", "A::operator()"},
		{"A<int>::operator std::vector<int>", "A::operator std::vector"},
		{"A<&B::operator< >::run", "A::run"},
		{"A<decltype(p->x)>::run", "A::run"},
		{"cooperator<int>", "cooperator"},
		{"(anonymous namespace)::run<int>::{lambda()#1}", "(anonymous namespace)::run::{lambda()#1}"},
		// No template arguments.
		{"<lambda>", "<lambda>"},
		{"java.util.HashMap.<init>", "java.util.HashMap.<init>"},
		{"a < b", "a < b"},
		// A name that the limit of the length cut off.
		{"A<B<int>, C<lo", "A"},
	} {
		if got := templateBase(tt.name); got != tt.want {
			t.Errorf("templateBase(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// The base name of a C++ name is what the demangler prints without template
// parameters.
func TestTemplateBaseMatchesDemangler(t *testing.T) {
	for _, mangled := range []string{
		fillKernel,
		"_ZN2at6native29vectorized_elementwise_kernelILi4ENS0_10AbsFunctorIfEESt5arrayIPcLm2EEEEviT0_T1_",
		"_ZN1AltIiEEbRKT_",
		"_ZN1AlsIiEERS_RKT_",
		"_ZNK1AIiEclIfEEvT_",
		"_ZN1AIiEcvT_IfEEv",
		"_ZN12_GLOBAL__N_13runIiEEvT_",
		"_ZZN3fooIiE3barEvENKUlvE_clEv",
		"_ZNSt6vectorIiSaIiEE9push_backERKi",
		"_ZN6thrust8cuda_cub4core13_kernel_agentINS0_14__parallel_for16ParallelForAgentINS0_11__transform17unary_transform_fIPfS7_NS5_14no_stencil_tagENS_6negateIfEENS5_21always_true_predicateEEElEESC_lEEvT0_T1_",
	} {
		opts := []demangle.Option{demangle.NoParams, demangle.NoEnclosingParams}
		name, err := demangle.ToString(mangled, opts...)
		if err != nil {
			t.Errorf("%s: %v", mangled, err)
			continue
		}
		want := demangle.Filter(mangled, append(opts, demangle.NoTemplateParams)...)
		if got := templateBase(name); got != want {
			t.Errorf("templateBase(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestToGPUFlamegraphEmpty(t *testing.T) {
	for _, profiles := range []map[string][]store.ProfileEntry{
		nil,
		{"samples(count)": newGPUFixture().entries()},
		{"gpu_kernel_time(nanoseconds)": {{}}},
	} {
		root := ToGPUFlamegraph(profiles).Root
		if root == nil || root.Value != 0 || len(root.Children) != 0 {
			t.Errorf("got %+v, want an empty root", root)
		}
	}
}

func TestToGPUFlamegraphLimitsShapes(t *testing.T) {
	f := newGPUFixture()
	var samples []*profilespb.Sample
	for i := 1; i <= maxGPUShapes+2; i++ {
		samples = append(samples, f.shaped(f.sample(int64(i), "k@cuda"), strconv.Itoa(i)+"x1x1", "32x1x1"))
	}
	root := ToGPUFlamegraph(map[string][]store.ProfileEntry{
		"gpu_kernel_time(nanoseconds)": f.entries(samples...),
	}).Root

	work := gpuNodeAt(root, "k").Work
	if len(work.Shapes) != maxGPUShapes || work.OtherShapes != 2 {
		t.Fatalf("%d shapes and %d others, want %d and 2", len(work.Shapes), work.OtherShapes, maxGPUShapes)
	}
	if want := (GPUShape{Grid: "10x1x1", Block: "32x1x1", Time: 10}); work.Shapes[0] != want {
		t.Errorf("first shape = %+v, want %+v", work.Shapes[0], want)
	}
}

func TestToGPUFlamegraphLimitsRoutes(t *testing.T) {
	f := newGPUFixture()
	var samples []*profilespb.Sample
	for i := 1; i <= maxGPURoutes+2; i++ {
		samples = append(samples, f.routed(f.sample(int64(i), "memcpy:HtoD@cuda"), "m"+strconv.Itoa(i), "device"))
	}
	// Only the source is known.
	samples = append(samples, f.sample(100, "memcpy:HtoD@cuda"))
	last := samples[len(samples)-1]
	last.AttributeIndices = append(last.AttributeIndices, f.attr(gpuSourceKey, "pinned"))

	root := ToGPUFlamegraph(map[string][]store.ProfileEntry{
		"gpu_mem_bytes(bytes)": f.entries(samples...),
	}).Root

	work := gpuNodeAt(root, "memcpy:HtoD").Work
	if len(work.Routes) != maxGPURoutes || work.OtherRoutes != 3 {
		t.Fatalf("%d routes and %d others, want %d and 3", len(work.Routes), work.OtherRoutes, maxGPURoutes)
	}
	want := []GPURoute{{Src: "pinned", Bytes: 100}, {Src: "m10", Dst: "device", Bytes: 10}}
	if !reflect.DeepEqual(work.Routes[:2], want) {
		t.Errorf("first routes = %+v, want %+v", work.Routes[:2], want)
	}
}

func TestSampleTotal(t *testing.T) {
	tests := []struct {
		sample *profilespb.Sample
		want   int64
	}{
		{&profilespb.Sample{}, 0},
		{&profilespb.Sample{Values: []int64{5}}, 5},
		// One value for each timestamp.
		{&profilespb.Sample{Values: []int64{5, 7}, TimestampsUnixNano: []uint64{1, 2}}, 12},
		{&profilespb.Sample{TimestampsUnixNano: []uint64{1, 2, 3}}, 3},
		{&profilespb.Sample{Values: []int64{5, -7}}, 5},
		{&profilespb.Sample{Values: []int64{1 << 62, 1 << 62, 1 << 62}}, 1<<63 - 1},
	}
	for _, tt := range tests {
		if got := sampleTotal(tt.sample); got != tt.want {
			t.Errorf("sampleTotal(%v) = %d, want %d", tt.sample, got, tt.want)
		}
	}
}
