package content

import (
	"fmt"
	"net/url"
	"strings"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/go-shiori/go-readability"
)

// ProcessOptions controls content extraction and conversion.
type ProcessOptions struct {
	ExtractContent bool
	MaxLength      int
	ReturnHtml     bool
}

// Process extracts and converts page HTML to Markdown (or raw HTML).
// rawURL is used by go-readability to resolve relative links.
func Process(rawHTML, title, rawURL string, opts ProcessOptions) (string, error) {
	src := rawHTML

	if opts.ExtractContent {
		u, err := url.Parse(rawURL)
		if err != nil {
			u = &url.URL{}
		}
		article, err := readability.FromReader(strings.NewReader(rawHTML), u)
		if err == nil {
			src = article.Content
		}
	}

	var result string
	if opts.ReturnHtml {
		result = src
	} else {
		markdown, err := htmltomarkdown.ConvertString(src)
		if err != nil {
			return "", fmt.Errorf("html-to-markdown: %w", err)
		}
		result = markdown
	}

	if opts.MaxLength > 0 {
		runes := []rune(result)
		if len(runes) > opts.MaxLength {
			result = string(runes[:opts.MaxLength])
		}
	}

	return result, nil
}
