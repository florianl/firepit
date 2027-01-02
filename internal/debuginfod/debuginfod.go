// Package debuginfod gets the function names of executables from a debuginfod
// server. The key is the GNU build ID, thus the executable is not necessary.
package debuginfod

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	workers  = 4
	queueLen = 256
	// The server can get the file from a different server first.
	requestTimeout = 2 * time.Minute
	// The symbols of very large executables do not go into the cache.
	maxSectionBytes = 64 << 20
	maxCacheBytes   = 128 << 20
	// The approximate size of a cache entry without symbols.
	entryBytes = 128
	// A server does not know most executables that are not from a distribution.
	retryMiss = time.Hour
	// The server keeps an error answer for minutes.
	retryError = 5 * time.Minute
)

var (
	errNotFound = errors.New("not found")
	errTooLarge = errors.New("section too large")
)

// Client gets the symbols of executables from a debuginfod server and keeps
// them. A request takes seconds, thus the client makes it in the background.
type Client struct {
	url   string
	http  *http.Client
	queue chan string
	// updated has a value if new symbols arrived since the last receive.
	updated chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	entries map[string]*entry // build ID → entry
	bytes   int64
	// Counters for Metrics.
	found, notFound, failed uint64
}

type entry struct {
	syms    *Symbols  // nil until the server gave the symbols
	pending bool      // a request is in the queue or in work
	retry   time.Time // no new request before this time
	used    time.Time
}

// New returns a client for the debuginfod server at url.
func New(url string) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		url:     strings.TrimRight(url, "/"),
		http:    &http.Client{Timeout: requestTimeout},
		queue:   make(chan string, queueLen),
		updated: make(chan struct{}, 1),
		ctx:     ctx,
		cancel:  cancel,
		entries: make(map[string]*entry),
	}
	for range workers {
		go c.work()
	}
	return c
}

// Close stops the requests to the server.
func (c *Client) Close() {
	c.cancel()
}

// Updated returns a channel that receives a value after new symbols arrived.
func (c *Client) Updated() <-chan struct{} {
	return c.updated
}

// Symbols returns the symbols of the executable with the GNU build ID, or nil
// if the client does not have them. In that case the client asks the server,
// and a later call can return the symbols.
func (c *Client) Symbols(buildID string) *Symbols {
	if !validBuildID(buildID) {
		return nil
	}
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[buildID]
	if e != nil {
		e.used = now
		if e.syms != nil || e.pending || now.Before(e.retry) {
			return e.syms
		}
	}
	select {
	case c.queue <- buildID:
		if e == nil {
			e = &entry{used: now}
			c.entries[buildID] = e
			c.bytes += entryBytes
		}
		e.pending = true
	default:
		// The queue is full. A later call asks again.
	}
	return nil
}

// validBuildID reports whether id is safe to put into a URL. The build ID
// comes from a profile, which is not trusted.
func validBuildID(id string) bool {
	if len(id) < 2 || len(id) > 128 || len(id)%2 != 0 {
		return false
	}
	for i := range len(id) {
		if c := id[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (c *Client) work() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case buildID := <-c.queue:
			syms, err := c.fetch(buildID)
			if err != nil && c.ctx.Err() == nil {
				slog.Debug("No symbols from debuginfod", "build_id", buildID, "error", err)
			}
			c.put(buildID, syms, err)
		}
	}
}

// put records the result of a request.
func (c *Client) put(buildID string, syms *Symbols, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[buildID]
	if e == nil {
		return
	}
	e.pending = false
	switch {
	case err == nil:
		e.syms = syms
		c.bytes += syms.bytes
		c.found++
		select {
		case c.updated <- struct{}{}:
		default:
		}
	case errors.Is(err, errNotFound), errors.Is(err, errTooLarge), errors.Is(err, errSymtab):
		e.retry = time.Now().Add(retryMiss)
		c.notFound++
	default:
		e.retry = time.Now().Add(retryError)
		c.failed++
	}

	// Remove the entries that were not in use for the longest time.
	for c.bytes > maxCacheBytes {
		oldest := ""
		for id, o := range c.entries {
			if o != e && !o.pending && (oldest == "" || o.used.Before(c.entries[oldest].used)) {
				oldest = id
			}
		}
		if oldest == "" {
			break
		}
		c.remove(oldest)
	}
	// Keep the entry without the symbols, or each call makes a new request.
	if c.bytes > maxCacheBytes && e.syms != nil {
		c.bytes -= e.syms.bytes
		e.syms = nil
		e.retry = time.Now().Add(retryMiss)
	}
}

func (c *Client) remove(buildID string) {
	c.bytes -= entryBytes
	if syms := c.entries[buildID].syms; syms != nil {
		c.bytes -= syms.bytes
	}
	delete(c.entries, buildID)
}

// fetch gets the symbols of one executable from the server. The two sections
// are much smaller than the full debug information.
func (c *Client) fetch(buildID string) (*Symbols, error) {
	// A server that gets its files from other servers answers a section
	// request only when it has the file. Without the file, it answers with an
	// error after 30 seconds and keeps this answer for minutes. A request for
	// the debug information makes the server get the file. The content is not
	// necessary, thus the client does not read it.
	if _, err := c.get(buildID, "debuginfo", false); err != nil {
		return nil, err
	}
	symtab, err := c.get(buildID, "section/.symtab", true)
	if err != nil {
		return nil, err
	}
	strtab, err := c.get(buildID, "section/.strtab", true)
	if err != nil {
		return nil, err
	}
	return parseSymtab(symtab, strtab)
}

// get requests an artifact of the executable and returns its content if
// content is set.
func (c *Client) get(buildID, artifact string, content bool) ([]byte, error) {
	data, err := c.do(buildID, artifact, content, false)
	var status statusError
	if errors.As(err, &status) && status >= 500 {
		// The server keeps an error answer for more than 15 minutes, also
		// after the cause is gone. This makes it try again.
		data, err = c.do(buildID, artifact, content, true)
	}
	return data, err
}

// statusError is an HTTP status that is not a usable answer.
type statusError int

func (e statusError) Error() string { return "HTTP status " + strconv.Itoa(int(e)) }

// do makes one request. With noCache, the server does not answer from its cache.
func (c *Client) do(buildID, artifact string, content, noCache bool) ([]byte, error) {
	url := c.url + "/buildid/" + buildID + "/" + artifact
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "firepit")
	if noCache {
		req.Header.Set("Cache-Control", "no-cache")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNotFound
	default:
		return nil, fmt.Errorf("%s: %w", artifact, statusError(resp.StatusCode))
	}
	if !content {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSectionBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSectionBytes {
		return nil, errTooLarge
	}
	return data, nil
}

// Metrics is a snapshot of the client state and counters.
type Metrics struct {
	Found      uint64 // executables with symbols from the server
	NotFound   uint64 // executables that the server does not know or that have no usable symbols
	Failed     uint64 // requests that the server did not answer
	CacheBytes int64
}

// Metrics returns the current metrics of the client.
func (c *Client) Metrics() Metrics {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Metrics{Found: c.found, NotFound: c.notFound, Failed: c.failed, CacheBytes: c.bytes}
}
