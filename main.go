package main

import (
	"bytes"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/llm-stuff/mcp-fetcher/internal/browser"
	"github.com/mark3labs/mcp-go/server"
)

func main() {
	port := flag.Int("port", envInt("PORT", 3000), "HTTP port to listen on")
	debug := flag.Bool("debug", false, "Run browser in headed mode (visible window)")
	flag.Parse()

	bc, err := browser.New(*debug)
	if err != nil {
		log.Fatalf("create browser client: %v", err)
	}
	defer bc.Close()

	s := server.NewMCPServer("mcp-fetcher", "1.0.0",
		server.WithToolCapabilities(false),
	)
	s.AddTool(fetchUrlTool, makeFetchHandler(bc, *debug))
	s.AddTool(getDatetimeTool, makeGetDatetimeHandler())
	s.AddTool(javascriptEvalTool, makeJavascriptEvalHandler(bc))
	log.Printf("registered %d tool(s): fetch_url, get_datetime, javascript_eval", len(s.ListTools()))

	addr := ":" + strconv.Itoa(*port)
	baseURL := "http://localhost" + addr
	log.Printf("MCP fetcher starting on %s (debug: %v)", baseURL, *debug)
	log.Printf("  streamable HTTP : %s/mcp", baseURL)
	log.Printf("  SSE             : %s/sse", baseURL)

	streamable := server.NewStreamableHTTPServer(s, server.WithStateLess(true))
	sse := server.NewSSEServer(s, server.WithBaseURL(baseURL))

	mux := http.NewServeMux()
	mux.Handle("/mcp", streamable)
	mux.Handle("/sse", streamable) // clients that POST to /sse use streamable HTTP
	mux.Handle("/message", sse)    // legacy SSE POST endpoint

	srv := &http.Server{
		Addr:    addr,
		Handler: corsMiddleware(logMiddleware(mux)),
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			// Echo back whatever headers the client requests rather than maintaining a fixed list.
			if req := r.Header.Get("Access-Control-Request-Headers"); req != "" {
				w.Header().Set("Access-Control-Allow-Headers", req)
			} else {
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Last-Event-ID, Authorization")
			}
			w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Wrap w so CORS headers are injected at WriteHeader time,
		// after the handler has set its own headers but before they're sent.
		next.ServeHTTP(&corsWriter{ResponseWriter: w}, r)
	})
}

// corsWriter injects Access-Control headers the moment WriteHeader (or the
// first Write) commits the response, so no handler can accidentally clear them.
type corsWriter struct {
	http.ResponseWriter
	done bool
}

func (c *corsWriter) inject() {
	if !c.done {
		c.done = true
		h := c.ResponseWriter.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
	}
}

func (c *corsWriter) WriteHeader(code int) {
	c.inject()
	c.ResponseWriter.WriteHeader(code)
}

func (c *corsWriter) Write(b []byte) (int, error) {
	c.inject()
	return c.ResponseWriter.Write(b)
}

func (c *corsWriter) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		var reqBody string
		if r.Method == http.MethodPost && r.Body != nil {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			reqBody = string(body)
		}

		rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)

		if reqBody != "" {
			log.Printf("%s %s %d %s  req: %s", r.Method, r.RequestURI, rw.status, time.Since(start), reqBody)
		} else {
			log.Printf("%s %s %d %s", r.Method, r.RequestURI, rw.status, time.Since(start))
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func envStr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
