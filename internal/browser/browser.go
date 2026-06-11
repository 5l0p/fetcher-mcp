package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

var userAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/123.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/123.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:123.0) Gecko/20100101 Firefox/123.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:123.0) Gecko/20100101 Firefox/123.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.3 Safari/605.1.15",
}

type viewport struct{ Width, Height int }

var viewports = []viewport{
	{1920, 1080},
	{1366, 768},
	{1536, 864},
	{1440, 900},
	{1280, 720},
}

const antiDetectionScript = `() => {
	Object.defineProperty(navigator, 'webdriver', { get: () => false });
	delete window.cdc_adoQpoasnfa76pfcZLmcfl_Array;
	delete window.cdc_adoQpoasnfa76pfcZLmcfl_Promise;
	delete window.cdc_adoQpoasnfa76pfcZLmcfl_Symbol;
	if (!window.chrome) { window.chrome = { runtime: {} }; }
	Object.defineProperty(navigator, 'languages', { get: () => ['en-US', 'en'] });
}`

var blockedResourceTypes = map[network.ResourceType]bool{
	network.ResourceTypeImage:      true,
	network.ResourceTypeStylesheet: true,
	network.ResourceTypeFont:       true,
	network.ResourceTypeMedia:      true,
}

// FetchOptions controls page fetching behaviour.
type FetchOptions struct {
	Timeout           float64
	WaitUntil         string
	WaitForNavigation bool
	NavigationTimeout float64
	DisableMedia      bool
	Debug             bool // allocator-level only; has no effect per-request
}

// Client wraps a persistent chromedp allocator (Chrome process).
type Client struct {
	allocCtx    context.Context
	allocCancel context.CancelFunc
}

// New creates a Client, launching Chrome. debug=true runs in headed mode.
func New(debug bool) (*Client, error) {
	opts := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.NoSandbox,
		chromedp.Flag("disable-setuid-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-infobars", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("ignore-certificate-errors", true),
	}
	if !debug {
		opts = append(opts, chromedp.Headless)
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)

	// Pre-warm: surface "chrome binary not found" at startup, not on first request.
	verifyCtx, verifyCancel := chromedp.NewContext(allocCtx)
	defer verifyCancel()
	if err := chromedp.Run(verifyCtx); err != nil {
		allocCancel()
		return nil, fmt.Errorf("launch browser: %w", err)
	}

	return &Client{allocCtx: allocCtx, allocCancel: allocCancel}, nil
}

// FetchPage navigates to url and returns the full page HTML and title.
func (c *Client) FetchPage(ctx context.Context, url string, opts FetchOptions) (html, title string, err error) {
	vp := viewports[rand.Intn(len(viewports))]
	ua := userAgents[rand.Intn(len(userAgents))]
	deviceScaleFactor := 1.0
	if rand.Intn(2) == 0 {
		deviceScaleFactor = 2.0
	}

	timeoutMs := opts.Timeout
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}

	tabCtx, tabCancel := chromedp.NewContext(c.allocCtx)
	defer tabCancel()
	tabCtx, tabCancel2 := context.WithTimeout(tabCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer tabCancel2()

	if opts.DisableMedia {
		// Use cdp.WithExecutor to bypass chromedp's task lock; the Run goroutine
		// holds that lock during navigation, so calling back through tabCtx would deadlock.
		chromedp.ListenTarget(tabCtx, func(ev interface{}) {
			if e, ok := ev.(*fetch.EventRequestPaused); ok {
				go func() {
					execCtx := cdp.WithExecutor(tabCtx, chromedp.FromContext(tabCtx).Target)
					if blockedResourceTypes[e.ResourceType] {
						_ = fetch.FailRequest(e.RequestID, network.ErrorReasonBlockedByClient).Do(execCtx)
					} else {
						_ = fetch.ContinueRequest(e.RequestID).Do(execCtx)
					}
				}()
			}
		})
	}

	actions := []chromedp.Action{
		chromedp.ActionFunc(func(ctx context.Context) error {
			return emulation.SetDeviceMetricsOverride(int64(vp.Width), int64(vp.Height), deviceScaleFactor, false).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return emulation.SetUserAgentOverride(ua).WithAcceptLanguage("en-US,en;q=0.9").Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return emulation.SetTimezoneOverride("America/New_York").Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return emulation.SetLocaleOverride().WithLocale("en-US").Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return network.SetExtraHTTPHeaders(network.Headers{
				"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8",
				"Accept-Language":           "en-US,en;q=0.9",
				"Accept-Encoding":           "gzip, deflate, br",
				"DNT":                       "1",
				"Connection":                "keep-alive",
				"Upgrade-Insecure-Requests": "1",
				"Sec-Fetch-Dest":            "document",
				"Sec-Fetch-Mode":            "navigate",
				"Sec-Fetch-Site":            "none",
				"Sec-Fetch-User":            "?1",
				"Cache-Control":             "max-age=0",
			}).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(antiDetectionScript).Do(ctx)
			return err
		}),
	}

	if opts.DisableMedia {
		actions = append(actions, chromedp.ActionFunc(func(ctx context.Context) error {
			return fetch.Enable().WithPatterns([]*fetch.RequestPattern{
				{URLPattern: "*", RequestStage: fetch.RequestStageRequest},
			}).Do(ctx)
		}))
	}

	actions = append(actions, navigateWithWaitUntil(url, opts.WaitUntil))

	if opts.WaitForNavigation {
		navTimeout := opts.NavigationTimeout
		if navTimeout <= 0 {
			navTimeout = 10000
		}
		actions = append(actions, chromedp.ActionFunc(func(ctx context.Context) error {
			waitCtx, cancel := context.WithTimeout(ctx, time.Duration(navTimeout)*time.Millisecond)
			defer cancel()
			return chromedp.WaitReady("body", chromedp.ByQuery).Do(waitCtx)
		}))
	}

	var htmlContent, pageTitle string
	actions = append(actions,
		chromedp.Evaluate("document.documentElement.outerHTML", &htmlContent),
		chromedp.Title(&pageTitle),
	)

	if err := chromedp.Run(tabCtx, actions...); err != nil {
		log.Printf("navigation warning for %s: %v — attempting content retrieval anyway", url, err)
		var partialHTML, partialTitle string
		_ = chromedp.Run(tabCtx,
			chromedp.Evaluate("document.documentElement.outerHTML", &partialHTML),
			chromedp.Title(&partialTitle),
		)
		if partialHTML != "" {
			return partialHTML, partialTitle, nil
		}
		return "", "", fmt.Errorf("navigate %s: %w", url, err)
	}

	return htmlContent, pageTitle, nil
}

// Close shuts down the browser.
func (c *Client) Close() {
	c.allocCancel()
}

// EvalOptions controls javascript evaluation behaviour.
type EvalOptions struct {
	URL     string  // optional: navigate to this URL before evaluating
	Timeout float64 // milliseconds (default: 30000)
}

// EvalJS evaluates script in a fresh browser tab and returns the result.
// If opts.URL is set, the page is loaded first so the script runs in that context.
// The return value is JSON-encoded, except plain strings which are returned as-is.
func (c *Client) EvalJS(ctx context.Context, script string, opts EvalOptions) (string, error) {
	timeoutMs := opts.Timeout
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}

	tabCtx, tabCancel := chromedp.NewContext(c.allocCtx)
	defer tabCancel()
	tabCtx, tabCancel2 := context.WithTimeout(tabCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer tabCancel2()

	// Collect console output before any actions so we don't miss early events.
	var consoleMu sync.Mutex
	var consoleLines []string
	chromedp.ListenTarget(tabCtx, func(ev interface{}) {
		e, ok := ev.(*cdpruntime.EventConsoleAPICalled)
		if !ok {
			return
		}
		var parts []string
		for _, arg := range e.Args {
			if len(arg.Value) > 0 {
				var v interface{}
				if err := json.Unmarshal(arg.Value, &v); err == nil {
					if s, ok := v.(string); ok {
						parts = append(parts, s)
					} else {
						b, _ := json.Marshal(v)
						parts = append(parts, string(b))
					}
				} else {
					parts = append(parts, string(arg.Value))
				}
			} else if arg.Description != "" {
				parts = append(parts, arg.Description)
			}
		}
		line := strings.Join(parts, " ")
		if e.Type != "log" {
			line = "[" + string(e.Type) + "] " + line
		}
		consoleMu.Lock()
		consoleLines = append(consoleLines, line)
		consoleMu.Unlock()
	})

	// Runtime.enable is required to receive consoleAPICalled events.
	if err := chromedp.Run(tabCtx, cdpruntime.Enable()); err != nil {
		return "", fmt.Errorf("enable runtime: %w", err)
	}

	if opts.URL != "" {
		if err := chromedp.Run(tabCtx, chromedp.Navigate(opts.URL)); err != nil {
			return "", fmt.Errorf("navigate: %w", err)
		}
	}

	// Runtime.evaluate requires an expression; wrap in an IIFE if needed so
	// that statement-style scripts (with return, const, etc.) also work.
	var result interface{}
	err := chromedp.Run(tabCtx, chromedp.Evaluate(script, &result))
	if err != nil && strings.Contains(err.Error(), "SyntaxError") {
		wrapped := fmt.Sprintf("(function(){\n%s\n})()", script)
		err = chromedp.Run(tabCtx, chromedp.Evaluate(wrapped, &result))
	}
	if err != nil {
		return "", fmt.Errorf("eval: %w", err)
	}

	consoleMu.Lock()
	logs := make([]string, len(consoleLines))
	copy(logs, consoleLines)
	consoleMu.Unlock()

	var returnStr string
	if result != nil {
		if s, ok := result.(string); ok {
			returnStr = s
		} else {
			b, _ := json.Marshal(result)
			returnStr = string(b)
		}
	}

	if len(logs) > 0 && returnStr != "" {
		return strings.Join(logs, "\n") + "\n→ " + returnStr, nil
	}
	if len(logs) > 0 {
		return strings.Join(logs, "\n"), nil
	}
	if returnStr != "" {
		return returnStr, nil
	}
	return "undefined", nil
}

func navigateWithWaitUntil(url, waitUntil string) chromedp.ActionFunc {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		switch waitUntil {
		case "commit":
			_, _, _, _, err := page.Navigate(url).Do(ctx)
			return err
		case "domcontentloaded":
			ch := make(chan struct{}, 1)
			chromedp.ListenTarget(ctx, func(ev interface{}) {
				if _, ok := ev.(*page.EventDomContentEventFired); ok {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			})
			if _, _, _, _, err := page.Navigate(url).Do(ctx); err != nil {
				return err
			}
			select {
			case <-ch:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		case "networkidle":
			if err := chromedp.Navigate(url).Do(ctx); err != nil {
				return err
			}
			return chromedp.Sleep(500 * time.Millisecond).Do(ctx)
		default: // "load"
			return chromedp.Navigate(url).Do(ctx)
		}
	})
}
