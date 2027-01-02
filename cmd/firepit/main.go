package main

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"regexp"
	rpprof "runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	_ "google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/florianl/firepit/internal/profiler"
	"github.com/florianl/firepit/internal/receiver"
	"github.com/florianl/firepit/internal/store"

	collectorprofiles "go.opentelemetry.io/proto/otlp/collector/profiles/v1development"
)

//go:embed web
var webFS embed.FS

// validBasePathRE allows only characters that are safe in a URL path and in a JS
// single-quoted string literal.
var validBasePathRE = regexp.MustCompile(validBasePathChars)

const validBasePathChars = `^[/a-zA-Z0-9\-_.~]*$`

// Config holds the configuration for firepit
type Config struct {
	GRPCAddr         string
	HTTPAddr         string
	WebAddr          string
	FromFile         string
	BasePath         string
	ProfileTTL       time.Duration
	CleanupInterval  time.Duration
	MaxBodySize      int64
	MaxStorageBytes  int64
	RuntimeProfiling bool
	// NoDemangle keeps C++ and Rust function names as the profiler sent them.
	NoDemangle bool
	// VirtualFrames lists attribute keys rendered as virtual frames by default.
	VirtualFrames []string
	// GPUView shows the GPU Work view, which is experimental and thus off by default.
	GPUView bool
	// Debuginfod gets the names of native frames from debuginfodURL. It is
	// experimental and sends build IDs to that server, thus it is off by default.
	Debuginfod bool
}

// debuginfodURL is a public server that also asks the servers of the Linux distributions.
const debuginfodURL = "https://debuginfod.elfutils.org"

// loadConfig loads configuration from environment variables and command-line flags
func loadConfig() Config {
	cfg := loadConfigFromEnv(os.Getenv)

	// Flags override environment variables.
	flag.StringVar(&cfg.GRPCAddr, "grpc-addr", cfg.GRPCAddr, "gRPC server address")
	flag.StringVar(&cfg.HTTPAddr, "http-addr", cfg.HTTPAddr, "HTTP/OTLP server address")
	flag.StringVar(&cfg.WebAddr, "web-addr", cfg.WebAddr, "Web UI server address")
	flag.StringVar(&cfg.BasePath, "base-path", cfg.BasePath, "Base path prefix for the web UI (e.g. /firepit)")
	flag.DurationVar(&cfg.ProfileTTL, "profile-ttl", cfg.ProfileTTL, "Profile retention TTL")
	flag.DurationVar(&cfg.CleanupInterval, "cleanup-interval", cfg.CleanupInterval, "Cleanup interval")
	flag.Int64Var(&cfg.MaxBodySize, "max-body-size", cfg.MaxBodySize, "Maximum request body size in bytes")
	flag.Int64Var(&cfg.MaxStorageBytes, "max-storage-bytes", cfg.MaxStorageBytes, "Maximum total profile storage in bytes (0 = unlimited)")
	flag.BoolVar(&cfg.RuntimeProfiling, "pprof", false, "Serve runtime profiling data via http")
	flag.BoolVar(&cfg.GPUView, "gpu-view", cfg.GPUView, "Show the experimental GPU Work view")
	flag.BoolVar(&cfg.Debuginfod, "debuginfod", cfg.Debuginfod, "Experimental: get the function names of native frames from "+debuginfodURL)
	flag.BoolVar(&cfg.NoDemangle, "no-demangle", cfg.NoDemangle, "Do not demangle C++ and Rust function names at ingest")
	flag.StringVar(&cfg.FromFile, "from-file", cfg.FromFile, "Path to a JSONL file of proto-JSON encoded profiles to load at startup")
	virtualFrames := strings.Join(cfg.VirtualFrames, ",")
	flag.StringVar(&virtualFrames, "virtual-frames", virtualFrames, "Comma separated attribute keys rendered as virtual frames on top of each stack (e.g. service.name,thread.name)")
	flag.Parse()

	cfg.VirtualFrames = profiler.ParseKeyList(virtualFrames)

	bp, err := normalizeBasePath(cfg.BasePath)
	if err != nil {
		slog.Error("Invalid base path", "error", err)
		os.Exit(1)
	}
	cfg.BasePath = bp
	return cfg
}

// normalizeBasePath ensures the base path has a leading slash and no trailing slash.
// It rejects any input not matching the regex validBasePathChars to prevent
// injection into the JS string literal in index.html.
func normalizeBasePath(p string) (string, error) {
	p = strings.TrimRight(p, "/")
	if p != "" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if p != "" && !validBasePathRE.MatchString(p) {
		return "", fmt.Errorf("base path %q contains characters not matching the regex %s",
			p, validBasePathChars)
	}
	return p, nil
}

// loadConfigFromEnv loads configuration from environment variables
func loadConfigFromEnv(getenv func(string) string) Config {
	cfg := Config{
		GRPCAddr:        ":4317",
		HTTPAddr:        ":4318",
		WebAddr:         ":8080",
		ProfileTTL:      5 * time.Minute,
		CleanupInterval: 30 * time.Second,
		MaxBodySize:     32 * 1024 * 1024,  // 32 MB
		MaxStorageBytes: 500 * 1024 * 1024, // 500 MB
	}

	parseEnv(getenv, "GRPC_ADDR", parseString, &cfg.GRPCAddr)
	parseEnv(getenv, "HTTP_ADDR", parseString, &cfg.HTTPAddr)
	parseEnv(getenv, "WEB_ADDR", parseString, &cfg.WebAddr)
	parseEnv(getenv, "PROFILE_TTL", time.ParseDuration, &cfg.ProfileTTL)
	parseEnv(getenv, "CLEANUP_INTERVAL", time.ParseDuration, &cfg.CleanupInterval)
	parseEnv(getenv, "MAX_BODY_SIZE", parseInt64, &cfg.MaxBodySize)
	parseEnv(getenv, "MAX_STORAGE_BYTES", parseInt64, &cfg.MaxStorageBytes)

	parseEnv(getenv, "BASE_PATH", parseString, &cfg.BasePath)
	parseEnv(getenv, "FROM_FILE", parseString, &cfg.FromFile)
	parseEnv(getenv, "GPU_VIEW", strconv.ParseBool, &cfg.GPUView)
	parseEnv(getenv, "DEBUGINFOD", strconv.ParseBool, &cfg.Debuginfod)
	parseEnv(getenv, "NO_DEMANGLE", strconv.ParseBool, &cfg.NoDemangle)
	if vf := getenv("VIRTUAL_FRAMES"); vf != "" {
		cfg.VirtualFrames = profiler.ParseKeyList(vf)
	}

	return cfg
}

// parseEnv sets dst to the parsed value of the environment variable name if
// it is set and valid.
func parseEnv[T any](getenv func(string) string, name string, parse func(string) (T, error), dst *T) {
	v := getenv(name)
	if v == "" {
		return
	}
	parsed, err := parse(v)
	if err != nil {
		slog.Warn("Invalid "+name, "error", err)
		return
	}
	*dst = parsed
}

func parseString(s string) (string, error) { return s, nil }

func parseInt64(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

func main() {
	cfg := loadConfig()

	ttl := cfg.ProfileTTL
	if cfg.FromFile != "" {
		ttl = 0 // disable TTL eviction when data comes from a file
	}
	var storeOpts []store.Option
	if cfg.NoDemangle {
		storeOpts = append(storeOpts, store.WithoutDemangle())
	}
	if cfg.Debuginfod {
		storeOpts = append(storeOpts, store.WithDebuginfod(debuginfodURL))
	}
	st := store.New(ttl, cfg.CleanupInterval, cfg.MaxStorageBytes, storeOpts...)
	defer st.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	slog.Info("Configuration loaded", "grpc_addr", cfg.GRPCAddr, "http_addr", cfg.HTTPAddr,
		"web_addr", cfg.WebAddr, "base_path", cfg.BasePath, "profile_ttl", cfg.ProfileTTL,
		"cleanup_interval", cfg.CleanupInterval, "max_body_size", cfg.MaxBodySize,
		"max_storage_bytes", cfg.MaxStorageBytes, "from_file", cfg.FromFile,
		"virtual_frames", cfg.VirtualFrames, "no_demangle", cfg.NoDemangle,
		"gpu_view", cfg.GPUView, "debuginfod", cfg.Debuginfod)

	metrics := &receiver.Metrics{}

	var wg sync.WaitGroup
	var grpcServer *grpc.Server
	var otlpServer *http.Server

	if cfg.FromFile != "" {
		if err := loadFromFile(st, cfg.FromFile); err != nil {
			slog.Error("Failed to load profiles from file", "file", cfg.FromFile,
				"error", err)
			os.Exit(1)
		}
	} else {
		grpcServer = startGRPCServer(st, metrics, cfg.GRPCAddr, &wg)
		otlpServer = startOTLPHTTPServer(st, metrics, cfg, &wg)
	}
	webServer := startWebUIServer(st, metrics, cfg, &wg)

	<-ctx.Done()
	slog.Info("Shutting down")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if grpcServer != nil {
		slog.Info("Stopping gRPC server")
		grpcServer.GracefulStop()
	}

	slog.Info("Stopping Web UI server")
	if err := webServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("web server shutdown", "error", err)
	}

	if otlpServer != nil {
		slog.Info("Stopping OTLP HTTP server")
		if err := otlpServer.Shutdown(shutdownCtx); err != nil {
			slog.Error("OTLP server shutdown", "error", err)
		}
	}

	wg.Wait()

	slog.Info("Shutdown complete")
}

// loadFromFile reads a JSON encoded file and tries to interpret it as ExportProfilesServiceRequest.
func loadFromFile(st *store.Store, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed opening %s: %v", path, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 64*1024*1024)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		req := &collectorprofiles.ExportProfilesServiceRequest{}
		if err := protojson.Unmarshal(line, req); err != nil {
			slog.Warn("Skipping unparseable line", "file", path, "line", line, "error", err)
			continue
		}
		st.Add(req.ResourceProfiles, req.Dictionary)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("failed reading %s: %v", path, err)
	}

	slog.Info("Loaded profiles from file", "file", path)

	return nil
}

func startGRPCServer(st *store.Store, metrics *receiver.Metrics, grpcAddr string, wg *sync.WaitGroup) *grpc.Server {
	lis, err := net.Listen("tcp", grpcAddr)
	if err != nil {
		slog.Error("Failed to listen on gRPC address", "addr", grpcAddr, "error", err)
		os.Exit(1)
	}

	grpcServer := grpc.NewServer(
		// Close connections of peers that went away.
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    defaultTimeouts.idle,
			Timeout: defaultTimeouts.readHeader,
		}),
	)
	collectorprofiles.RegisterProfilesServiceServer(grpcServer, receiver.New(st, metrics))

	slog.Info("gRPC server listening", "addr", grpcAddr)
	wg.Go(func() {
		if err := grpcServer.Serve(lis); err != nil {
			slog.Error("gRPC server error", "error", err)
		}
	})

	return grpcServer
}

// serverTimeouts limits how long a client may hold a connection. A zero value
// disables the limit.
type serverTimeouts struct {
	readHeader time.Duration
	read       time.Duration
	write      time.Duration
	idle       time.Duration
}

var defaultTimeouts = serverTimeouts{
	readHeader: 10 * time.Second,
	read:       time.Minute,
	write:      time.Minute,
	idle:       2 * time.Minute,
}

func newHTTPServer(addr string, handler http.Handler, timeouts serverTimeouts) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: timeouts.readHeader,
		ReadTimeout:       timeouts.read,
		WriteTimeout:      timeouts.write,
		IdleTimeout:       timeouts.idle,
	}
}

// buildWebUI returns the web UI handler and a function to release its resources.
func buildWebUI(st *store.Store, metrics *receiver.Metrics, cfg Config) (*http.ServeMux, func()) {
	mux := http.NewServeMux()
	done := make(chan struct{})
	agg := profiler.NewAggregator(st)
	stop := sync.OnceFunc(func() {
		close(done)
		agg.Close()
	})
	base := cfg.BasePath

	fsub, err := fs.Sub(webFS, "web")
	if err != nil {
		slog.Error("Failed to create sub filesystem", "error", err)
		os.Exit(1)
	}

	indexBytes, err := webFS.ReadFile("web/index.html")
	if err != nil {
		slog.Error("Failed to read index.html", "error", err)
		os.Exit(1)
	}
	indexHTML := bytes.ReplaceAll(indexBytes, []byte("FIREPIT_BASE_PATH"), []byte(cfg.BasePath))

	static, err := newStaticFiles(fsub, indexHTML)
	if err != nil {
		slog.Error("Failed to load web UI files", "error", err)
		os.Exit(1)
	}

	mux.Handle(base+"/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		static.serve(w, r, strings.TrimPrefix(r.URL.Path, base))
	}))

	// Cache uncompressed responses and compress per request
	cache := newResponseCache(st)
	mux.HandleFunc(base+"/api/flamegraph", compressResponse(cache.wrap(handleFlamegraph(st, agg, cfg.VirtualFrames))))
	mux.HandleFunc(base+"/api/flamescope", compressResponse(cache.wrap(handleFlamescope(st))))
	mux.HandleFunc(base+"/api/spectrogram", compressResponse(cache.wrap(handleSpectrogram(st))))
	mux.HandleFunc(base+"/api/sandwich", compressResponse(cache.wrap(handleSandwich(st, agg, cfg.VirtualFrames))))
	mux.HandleFunc(base+"/api/sandwich-detail", compressResponse(cache.wrap(handleSandwichDetail(st, agg, cfg.VirtualFrames))))
	if cfg.GPUView {
		mux.HandleFunc(base+"/api/gpu-flamegraph", compressResponse(cache.wrap(handleGPUFlamegraph(st))))
	}
	mux.HandleFunc(base+"/api/profiles", compressResponse(cache.wrap(handleProfiles(st))))
	mux.HandleFunc(base+"/api/resource-attributes", compressResponse(cache.wrap(handleResourceAttributes(st))))
	mux.HandleFunc(base+"/api/attribute-keys", compressResponse(cache.wrap(handleAttributeKeys(st))))
	mux.HandleFunc(base+"/api/config", compressResponse(handleConfig(cfg)))
	mux.HandleFunc(base+"/api/events", handleEvents(st, done, eventMinInterval, eventHeartbeat))
	// Other websites must not remove the profiles.
	mux.Handle(base+"/api/clear", http.NewCrossOriginProtection().Handler(handleClear(st)))

	mux.HandleFunc(base+"/metrics", handleMetrics(st, metrics, time.Now()))
	mux.HandleFunc(base+"/healthz", handleHealth)
	// Probes may not know the base path.
	if base != "" {
		mux.HandleFunc("/healthz", handleHealth)
	}

	prefix := base + "/debug/pprof"
	if cfg.RuntimeProfiling {
		mux.HandleFunc(prefix+"/", pprof.Index)
		mux.HandleFunc(prefix+"/cmdline", pprof.Cmdline)
		mux.HandleFunc(prefix+"/profile", pprof.Profile)
		mux.HandleFunc(prefix+"/symbol", pprof.Symbol)
		mux.HandleFunc(prefix+"/trace", pprof.Trace)
		for _, p := range rpprof.Profiles() {
			mux.Handle(prefix+"/"+p.Name(), pprof.Handler(p.Name()))
		}
	}

	if base != "" {
		mux.Handle("/", http.RedirectHandler(base+"/", http.StatusMovedPermanently))
	}

	return mux, stop
}

func startWebUIServer(st *store.Store, metrics *receiver.Metrics, cfg Config, wg *sync.WaitGroup) *http.Server {
	mux, stop := buildWebUI(st, metrics, cfg)

	// Runtime profiling endpoints stream for as long as the client asks for.
	timeouts := defaultTimeouts
	timeouts.write = 0
	server := newHTTPServer(cfg.WebAddr, mux, timeouts)
	server.RegisterOnShutdown(stop)

	slog.Info("Web UI listening", "addr", cfg.WebAddr)
	slog.Info("Open browser to", "url", "http://localhost"+cfg.WebAddr+cfg.BasePath)

	wg.Go(func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("Web UI server error", "error", err)
		}
	})

	return server
}

func startOTLPHTTPServer(st *store.Store, metrics *receiver.Metrics, cfg Config, wg *sync.WaitGroup) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/profiles", receiver.NewHTTPHandler(st, cfg.MaxBodySize, metrics))

	server := newHTTPServer(cfg.HTTPAddr, mux, defaultTimeouts)

	slog.Info("OTLP HTTP server listening", "addr", cfg.HTTPAddr)

	wg.Go(func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("OTLP HTTP server error", "error", err)
		}
	})

	return server
}

// flamegraphOptions builds the flame graph options for r. The virtualFrames
// query parameter, if present, overrides the configured default keys.
func flamegraphOptions(r *http.Request, defaultVirtualFrames []string) profiler.Options {
	keys := defaultVirtualFrames
	if q := r.URL.Query(); q.Has("virtualFrames") {
		keys = profiler.ParseKeyList(q.Get("virtualFrames"))
	}
	return profiler.Options{VirtualFrameKeys: keys}
}

// namedJSON pairs a sample type with data that is already encoded as JSON.
type namedJSON struct {
	sampleType string
	data       json.RawMessage
}

// writeNamedJSON writes items as a JSON array of {"type", field} objects.
// The data is written as is, as encoding/json would validate it once more.
func writeNamedJSON(w http.ResponseWriter, field string, items []namedJSON) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		sampleType, _ := json.Marshal(item.sampleType)
		buf.WriteString(`{"type":`)
		buf.Write(sampleType)
		buf.WriteString(`,"` + field + `":`)
		buf.Write(item.data)
		buf.WriteByte('}')
	}
	buf.WriteString("]\n")
	w.Write(buf.Bytes())
}

// writeJSONError writes a JSON error response.
func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// writeEncodingError reports that a response could not be encoded.
func writeEncodingError(w http.ResponseWriter, err error) {
	slog.Error("Failed to encode response", "error", err)
	writeJSONError(w, http.StatusInternalServerError, "Failed to encode response")
}

// allowMethods reports whether r uses one of methods and responds with 405 otherwise.
func allowMethods(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	if slices.Contains(methods, r.Method) {
		return true
	}
	w.Header().Set("Allow", strings.Join(methods, ", "))
	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	return false
}

// getJSON returns a handler that serves next for GET requests with a JSON content type.
func getJSON(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		next(w, r)
	}
}

// handlePerSampleType serves the JSON that encode returns for each sample type.
func handlePerSampleType(st *store.Store, defaultVirtualFrames []string, field string,
	encode func(sampleType string, filters []string, opts profiler.Options) (json.RawMessage, error),
) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		filters := r.URL.Query()["resourceType"]
		opts := flamegraphOptions(r, defaultVirtualFrames)

		types := st.SampleTypes()
		items := make([]namedJSON, 0, len(types))
		for _, t := range types {
			data, err := encode(t, filters, opts)
			if err != nil {
				writeEncodingError(w, err)
				return
			}
			items = append(items, namedJSON{t, data})
		}

		writeNamedJSON(w, field, items)
	})
}

func handleFlamegraph(st *store.Store, agg *profiler.Aggregator, defaultVirtualFrames []string) http.HandlerFunc {
	return handlePerSampleType(st, defaultVirtualFrames, "root", agg.FlamegraphJSON)
}

func handleFlamescope(st *store.Store) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		filters := r.URL.Query()["resourceType"]

		types := st.SampleTypes()
		maps := make([]profiler.NamedFlamescope, 0, len(types))
		for _, t := range types {
			entries := st.ProfileEntries(t)
			entries = profiler.FilterByResource(entries, filters)
			hm := profiler.ToHeatMap(entries)
			maps = append(maps, profiler.NamedFlamescope{Type: t, Data: hm})
		}

		json.NewEncoder(w).Encode(maps)
	})
}

func handleSpectrogram(st *store.Store) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		filters := r.URL.Query()["resourceType"]

		types := st.SampleTypes()
		spectrograms := make([]profiler.NamedSpectrogram, 0, len(types))
		for _, t := range types {
			entries := st.ProfileEntries(t)
			entries = profiler.FilterByResource(entries, filters)
			spectrograms = append(spectrograms, profiler.NamedSpectrogram{Type: t, Data: profiler.ToSpectrogram(entries)})
		}

		json.NewEncoder(w).Encode(spectrograms)
	})
}

func handleProfiles(st *store.Store) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		count, minTime, maxTime, ok := st.Stats()

		info := map[string]any{
			"count": count,
		}

		if ok {
			timeRange := fmt.Sprintf("%s - %s", minTime.Format(time.RFC3339), maxTime.Format(time.RFC3339))
			info["timeRange"] = timeRange
		}

		json.NewEncoder(w).Encode(info)
	})
}

// resourceAttributeValues holds the values seen for a resource attribute key.
type resourceAttributeValues struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

// handleResourceAttributes lists the filterable resource attributes grouped by key.
func handleResourceAttributes(st *store.Store) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		// Attributes are sorted by key
		grouped := []resourceAttributeValues{}
		for _, attr := range st.ResourceAttributes() {
			if n := len(grouped); n == 0 || grouped[n-1].Key != attr.Key {
				grouped = append(grouped, resourceAttributeValues{Key: attr.Key})
			}
			last := &grouped[len(grouped)-1]
			last.Values = append(last.Values, attr.Value)
		}

		json.NewEncoder(w).Encode(grouped)
	})
}

func handleAttributeKeys(st *store.Store) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		keys := st.AttributeKeys()
		if keys == nil {
			keys = []string{}
		}

		json.NewEncoder(w).Encode(keys)
	})
}

// handleClear removes all profiles.
func handleClear(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}

		removed := st.Clear()
		slog.Info("Cleared profiles", "removed", removed)
		json.NewEncoder(w).Encode(map[string]int{"removed": removed})
	}
}

func handleConfig(cfg Config) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		virtualFrames := cfg.VirtualFrames
		if virtualFrames == nil {
			virtualFrames = []string{}
		}

		json.NewEncoder(w).Encode(map[string]any{
			"virtualFrames": virtualFrames,
			"gpuView":       cfg.GPUView,
		})
	})
}

func handleSandwich(st *store.Store, agg *profiler.Aggregator, defaultVirtualFrames []string) http.HandlerFunc {
	return handlePerSampleType(st, defaultVirtualFrames, "data",
		func(sampleType string, filters []string, opts profiler.Options) (data json.RawMessage, err error) {
			// root is only valid within the callback.
			agg.WithFlamegraph(sampleType, filters, opts, func(root *profiler.FlameNode) {
				data, err = json.Marshal(profiler.ToSandwich(root))
			})
			return data, err
		})
}

func handleSandwichDetail(st *store.Store, agg *profiler.Aggregator, defaultVirtualFrames []string) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		filters := r.URL.Query()["resourceType"]
		functionName := r.URL.Query().Get("functionName")
		sampleType := r.URL.Query().Get("sampleType")
		opts := flamegraphOptions(r, defaultVirtualFrames)

		if functionName == "" {
			writeJSONError(w, http.StatusBadRequest, "functionName parameter required")
			return
		}

		types := st.SampleTypes()
		if sampleType != "" {
			types = []string{sampleType}
		}

		result := make(map[string]any)
		foundInAnyType := false
		for _, t := range types {
			var sandwich *profiler.SandwichGraphs
			agg.WithFlamegraph(t, filters, opts, func(root *profiler.FlameNode) {
				sandwich = profiler.ExtractSandwichGraphs(root, functionName)
			})
			result[t] = sandwich
			if sandwich.Callers != nil || sandwich.Callees != nil {
				foundInAnyType = true
			}
		}

		if !foundInAnyType {
			writeJSONError(w, http.StatusNotFound, "Function not found")
			return
		}

		json.NewEncoder(w).Encode(result)
	})
}

func handleGPUFlamegraph(st *store.Store) http.HandlerFunc {
	return getJSON(func(w http.ResponseWriter, r *http.Request) {
		filters := r.URL.Query()["resourceType"]

		profiles := make(map[string][]store.ProfileEntry)
		for _, t := range st.SampleTypes() {
			if profiler.IsGPUProfile(t) {
				profiles[t] = profiler.FilterByResource(st.ProfileEntries(t), filters)
			}
		}

		if err := json.NewEncoder(w).Encode(profiler.ToGPUFlamegraph(profiles)); err != nil {
			writeEncodingError(w, err)
		}
	})
}
