package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/llm-stuff/mcp-fetcher/internal/browser"
	"github.com/llm-stuff/mcp-fetcher/internal/content"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

var fetchUrlTool = mcp.NewTool("fetch_url",
	mcp.WithDescription("Retrieve web page content from a specified URL"),
	mcp.WithString("url",
		mcp.Required(),
		mcp.Description("URL to fetch (must be http:// or https://)"),
	),
	mcp.WithNumber("timeout",
		mcp.Description("Page loading timeout in milliseconds (default: 30000)"),
	),
	mcp.WithString("waitUntil",
		mcp.Description("When navigation is complete: load, domcontentloaded, networkidle, commit (default: load)"),
	),
	mcp.WithBoolean("extractContent",
		mcp.Description("Intelligently extract main content using Readability (default: true)"),
	),
	mcp.WithNumber("maxLength",
		mcp.Description("Maximum character length of returned content, 0 = no limit (default: 0)"),
	),
	mcp.WithBoolean("returnHtml",
		mcp.Description("Return raw HTML instead of Markdown (default: false)"),
	),
	mcp.WithBoolean("waitForNavigation",
		mcp.Description("Wait for additional navigation after initial page load (default: false)"),
	),
	mcp.WithNumber("navigationTimeout",
		mcp.Description("Max wait time for additional navigation in milliseconds (default: 10000)"),
	),
	mcp.WithBoolean("disableMedia",
		mcp.Description("Block images, stylesheets, fonts, and media resources (default: true)"),
	),
	mcp.WithBoolean("debug",
		mcp.Description("Show browser window (overrides global --debug flag)"),
	),
)

func makeFetchHandler(bc *browser.Client, globalDebug bool) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		rawURL := req.GetString("url", "")
		if rawURL == "" {
			return mcp.NewToolResultError("url parameter is required"), nil
		}
		if err := validateURL(rawURL); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		// debug: explicit arg takes precedence over global flag
		debugSet := false
		debugVal := false
		if args := req.GetArguments(); args != nil {
			if v, ok := args["debug"].(bool); ok {
				debugSet = true
				debugVal = v
			}
		}
		if !debugSet {
			debugVal = globalDebug
		}

		bOpts := browser.FetchOptions{
			Timeout:           req.GetFloat("timeout", 30000),
			WaitUntil:         req.GetString("waitUntil", "load"),
			WaitForNavigation: req.GetBool("waitForNavigation", false),
			NavigationTimeout: req.GetFloat("navigationTimeout", 10000),
			DisableMedia:      req.GetBool("disableMedia", true),
			Debug:             debugVal,
		}

		cOpts := content.ProcessOptions{
			ExtractContent: req.GetBool("extractContent", true),
			MaxLength:      int(req.GetFloat("maxLength", 0)),
			ReturnHtml:     req.GetBool("returnHtml", false),
		}

		html, title, err := bc.FetchPage(ctx, rawURL, bOpts)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("fetch failed: %v", err)), nil
		}

		result, err := content.Process(html, title, rawURL, cOpts)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("content processing failed: %v", err)), nil
		}

		return mcp.NewToolResultText(result), nil
	}
}

var getDatetimeTool = mcp.NewTool("get_datetime",
	mcp.WithDescription("Return the current date and time"),
	mcp.WithString("timezone",
		mcp.Description("IANA timezone name, e.g. Europe/London or America/New_York (default: UTC)"),
	),
)

func makeGetDatetimeHandler() server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		tzName := req.GetString("timezone", "UTC")
		loc, err := time.LoadLocation(tzName)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("unknown timezone %q: %v", tzName, err)), nil
		}
		now := time.Now().In(loc)
		result := fmt.Sprintf("%s, %s %s", now.Weekday(), now.Month(), now.Format(time.RFC3339))
		return mcp.NewToolResultText(result), nil
	}
}

var javascriptEvalTool = mcp.NewTool("javascript_eval",
	mcp.WithDescription("Evaluate JavaScript in a real Chromium browser tab and return the result"),
	mcp.WithString("script",
		mcp.Required(),
		mcp.Description("JavaScript expression or statement(s) to evaluate"),
	),
	mcp.WithString("url",
		mcp.Description("Optional URL to navigate to before evaluating (default: blank page)"),
	),
	mcp.WithNumber("timeout",
		mcp.Description("Timeout in milliseconds (default: 30000)"),
	),
)

func makeJavascriptEvalHandler(bc *browser.Client) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		script := req.GetString("script", "")
		if script == "" {
			return mcp.NewToolResultError("script parameter is required"), nil
		}

		rawURL := req.GetString("url", "")
		if rawURL != "" {
			if err := validateURL(rawURL); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
		}

		result, err := bc.EvalJS(ctx, script, browser.EvalOptions{
			URL:     rawURL,
			Timeout: req.GetFloat("timeout", 30000),
		})
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("eval failed: %v", err)), nil
		}
		return mcp.NewToolResultText(result), nil
	}
}

func validateURL(rawURL string) error {
	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return fmt.Errorf("invalid URL protocol: only http:// and https:// are allowed")
	}
	return nil
}
