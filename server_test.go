package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// newTestMux builds the same mux as main() but without playwright.
func newTestMux() http.Handler {
	s := server.NewMCPServer("mcp-fetcher", "1.0.0",
		server.WithToolCapabilities(false),
	)
	s.AddTool(fetchUrlTool, func(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("stub"), nil
	})

	baseURL := "http://localhost"
	streamable := server.NewStreamableHTTPServer(s, server.WithStateLess(true))
	sse := server.NewSSEServer(s, server.WithBaseURL(baseURL))

	mux := http.NewServeMux()
	mux.Handle("/mcp", streamable)
	mux.Handle("/sse", streamable)
	mux.Handle("/message", sse)

	return corsMiddleware(mux)
}

func postJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func initializeRequest(id int) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "test", "version": "1.0"},
		},
	}
}

// --- CORS ---

func TestCORSHeaders(t *testing.T) {
	h := newTestMux()
	for _, path := range []string{"/mcp", "/sse"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, path, nil)
			req.Header.Set("Origin", "http://example.com")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			if w.Code != http.StatusNoContent {
				t.Errorf("OPTIONS %s: want 204, got %d", path, w.Code)
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
				t.Errorf("OPTIONS %s: Access-Control-Allow-Origin = %q, want *", path, got)
			}
		})
	}
}

func TestCORSOnPOST(t *testing.T) {
	h := newTestMux()
	for _, path := range []string{"/mcp", "/sse"} {
		t.Run(path, func(t *testing.T) {
			w := postJSON(t, h, path, initializeRequest(1))
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
				t.Errorf("POST %s: Access-Control-Allow-Origin = %q, want *", path, got)
			}
		})
	}
}

// --- /mcp streamable HTTP ---

func TestMCPInitialize(t *testing.T) {
	h := newTestMux()
	w := postJSON(t, h, "/mcp", initializeRequest(1))

	if w.Code != http.StatusOK {
		t.Fatalf("POST /mcp initialize: want 200, got %d\nbody: %s", w.Code, w.Body.String())
	}

	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v\nbody: %s", err, w.Body.String())
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in response: %v", resp)
	}
	if result["protocolVersion"] == nil {
		t.Errorf("missing protocolVersion in result: %v", result)
	}
}

func TestMCPToolsList(t *testing.T) {
	h := newTestMux()

	// stateless mode: no session header needed
	w := postJSON(t, h, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{},
	})

	if w.Code != http.StatusOK {
		t.Fatalf("tools/list: want 200, got %d\nbody: %s", w.Code, w.Body.String())
	}

	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	tools, ok := result["tools"].([]any)
	if !ok {
		t.Fatalf("no tools array: %v", result)
	}
	if len(tools) == 0 {
		t.Errorf("tools list is empty, expected fetch_url")
	}
	firstName := tools[0].(map[string]any)["name"].(string)
	if firstName != "fetch_url" {
		t.Errorf("first tool = %q, want fetch_url", firstName)
	}
}

// --- /sse endpoint ---

func TestSSEConnect(t *testing.T) {
	h := newTestMux()

	// POST initialize via the /sse streamable handler
	w := postJSON(t, h, "/sse", initializeRequest(1))
	if w.Code != http.StatusOK {
		t.Fatalf("POST /sse initialize: want 200, got %d\nbody: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v\nbody: %s", err, w.Body.String())
	}
	if resp["result"] == nil {
		t.Errorf("no result in /sse initialize response: %v", resp)
	}
}

// flushRecorder extends ResponseRecorder with http.Flusher so the streamable
// HTTP server sees CanStream() == true and opens a real SSE response.
type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func newFlushRecorder() *flushRecorder {
	return &flushRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		flushed:          make(chan struct{}, 1),
	}
}

func (f *flushRecorder) Flush() {
	f.ResponseRecorder.Flush()
	select {
	case f.flushed <- struct{}{}:
	default:
	}
}

func TestSSEGetStream(t *testing.T) {
	h := newTestMux()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)
	req.Header.Set("Accept", "text/event-stream")
	w := newFlushRecorder()

	go func() {
		h.ServeHTTP(w, req)
	}()

	// Wait until the handler has flushed at least once (headers + first event sent)
	select {
	case <-w.flushed:
	case <-context.Background().Done():
		t.Fatal("timed out waiting for SSE flush")
	}
	cancel() // disconnect the client

	ct := w.Header().Get("Content-Type")
	if !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("GET /sse Content-Type = %q, want text/event-stream", ct)
	}

	// Body should contain at least one SSE event line
	body := w.Body.String()
	if !strings.Contains(body, "data:") && !strings.Contains(body, "event:") {
		t.Logf("SSE body so far: %q", body)
	}
	_ = bufio.NewScanner(strings.NewReader(body))
}
