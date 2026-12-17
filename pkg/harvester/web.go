package harvester

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	md "github.com/JohannesKaufmann/html-to-markdown"
	"github.com/PuerkitoBio/goquery"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/gocolly/colly/v2"
)

// WebHarvester crawls public websites and converts them into OKF bundles.
type WebHarvester struct {
	startURL string
	maxDepth int
	llm      *LLMClassifier
}

// NewWebHarvester creates a new WebHarvester instance.
func NewWebHarvester(startURL string, maxDepth int, llm *LLMClassifier) *WebHarvester {
	return &WebHarvester{
		startURL: startURL,
		maxDepth: maxDepth,
		llm:      llm,
	}
}

// Harvest executes the crawler and returns a list of OKF concepts.
func (h *WebHarvester) Harvest(ctx context.Context) ([]*bundle.Concept, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	parsedURL, err := url.Parse(h.startURL)
	if err != nil {
		return nil, fmt.Errorf("invalid start URL: %w", err)
	}
	hostname := parsedURL.Hostname()
	if hostname == "" {
		return nil, fmt.Errorf("invalid start URL %q: missing hostname", h.startURL)
	}

	c := colly.NewCollector(
		colly.AllowedDomains(hostname),
		colly.MaxDepth(h.maxDepth),
		colly.Async(true),
	)

	// Rate limiting to avoid getting blocked
	if err := c.Limit(&colly.LimitRule{
		DomainGlob:  "*",
		Parallelism: 2,
		Delay:       500 * time.Millisecond,
	}); err != nil {
		return nil, fmt.Errorf("failed to set rate limit: %w", err)
	}

	var concepts []*bundle.Concept
	seenIDs := make(map[string]struct{})
	seenLinks := make(map[string]struct{})
	if startNorm, ok := normalizeCrawlURL(parsedURL); ok {
		seenLinks[startNorm] = struct{}{}
	}
	var mu sync.Mutex

	c.OnHTML("html", func(e *colly.HTMLElement) {
		if ctx.Err() != nil {
			return
		}

		doc := e.DOM

		// Extract crawlable links before stripping navigation/header/footer chrome.
		var links []string
		doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
			rawLink, exists := s.Attr("href")
			if !exists {
				return
			}
			norm, ok := normalizeCrawlLink(e.Request.URL, rawLink)
			if !ok {
				return
			}
			links = append(links, norm)
		})

		// Strip boilerplate/chrome for Markdown conversion.
		doc.Find("script, style, nav, footer, header, aside, .sidebar").Remove()

		htmlContent, err := doc.Html()
		if err != nil {
			fmt.Printf("Warning: failed to get HTML for %s: %v\n", e.Request.URL, err)
			return
		}

		// Convert HTML to Markdown, preserving parsedURL.Host (including explicit ports).
		converter := md.NewConverter(parsedURL.Host, true, nil)
		markdown, err := converter.ConvertString(htmlContent)
		if err != nil {
			fmt.Printf("Warning: failed to convert markdown for %s: %v\n", e.Request.URL, err)
			return
		}

		title := strings.TrimSpace(doc.Find("title").Text())

		// Extract Metadata using LLM (if provided)
		var fm bundle.Frontmatter
		if h.llm != nil {
			extractedFm, llmErr := h.llm.Classify(ctx, title, markdown)
			if llmErr != nil {
				fmt.Printf("Warning: LLM classification failed for %s: %v\n", e.Request.URL, llmErr)
				// Fallback
				fm = bundle.Frontmatter{
					Type:  "Documentation",
					Title: title,
				}
			} else {
				fm = extractedFm
			}
		} else {
			fm = bundle.Frontmatter{
				Type:  "Documentation",
				Title: title,
			}
		}

		// Always set the resource and generated actor metadata (OKF v0.3 §5.2)
		fm.Resource = e.Request.URL.String()
		fm.Generated = &bundle.ActorInfo{
			By: "okf-harvester/v0.3",
			At: time.Now().UTC().Format(time.RFC3339),
		}

		baseID := webConceptBaseID(e.Request.URL.Path)

		// Thread-safe concept path allocation and append
		mu.Lock()
		if ctx.Err() != nil {
			mu.Unlock()
			return
		}
		id, conceptPath := allocateWebConceptID(baseID, seenIDs)
		concept := &bundle.Concept{
			ID:          id,
			Path:        conceptPath,
			Frontmatter: fm,
			Body:        markdown,
		}
		concepts = append(concepts, concept)
		mu.Unlock()

		// Visit collected links, skipping duplicates and aborting on ctx cancellation.
		for _, link := range links {
			if ctx.Err() != nil {
				return
			}
			mu.Lock()
			if _, visited := seenLinks[link]; visited {
				mu.Unlock()
				continue
			}
			seenLinks[link] = struct{}{}
			mu.Unlock()

			_ = e.Request.Visit(link)
		}
	})

	c.OnRequest(func(r *colly.Request) {
		if ctx.Err() != nil {
			r.Abort()
			return
		}
		fmt.Printf("Crawling: %s\n", r.URL.String())
	})

	c.OnError(func(r *colly.Response, err error) {
		fmt.Printf("Request Error %s: %v\n", r.Request.URL.String(), err)
	})

	fmt.Printf("Starting web harvest at %s with max depth %d...\n", h.startURL, h.maxDepth)
	if err := c.Visit(h.startURL); err != nil {
		return nil, fmt.Errorf("visit failed: %w", err)
	}
	c.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return concepts, nil
}

func normalizeCrawlURL(u *url.URL) (string, bool) {
	if u == nil {
		return "", false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	copied := *u
	copied.Fragment = ""
	copied.RawFragment = ""
	if copied.Path == "" {
		copied.Path = "/"
	}
	return copied.String(), true
}

func normalizeCrawlLink(base *url.URL, rawHref string) (string, bool) {
	trimmed := strings.TrimSpace(rawHref)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	resolved, err := base.Parse(trimmed)
	if err != nil {
		return "", false
	}
	return normalizeCrawlURL(resolved)
}

func webConceptBaseID(rawPath string) string {
	hasTrailingSlash := rawPath == "" || strings.HasSuffix(rawPath, "/")
	cleaned := path.Clean("/" + rawPath)
	trimmed := strings.TrimPrefix(cleaned, "/")

	var rel string
	if trimmed == "" {
		rel = "overview"
	} else if hasTrailingSlash {
		rel = trimmed + "/overview"
	} else {
		dir, leaf := path.Split(trimmed)
		leaf = sanitizeWebLeafSegment(leaf)
		rel = dir + leaf
	}
	return "web/" + rel
}

func sanitizeWebLeafSegment(leaf string) string {
	switch strings.ToLower(leaf) {
	case "index", "index.md":
		return "index-page"
	case "log", "log.md":
		return "log-page"
	default:
		return leaf
	}
}

func allocateWebConceptID(baseID string, seen map[string]struct{}) (string, string) {
	id := baseID
	if _, exists := seen[id]; exists {
		for n := 2; ; n++ {
			candidate := fmt.Sprintf("%s-%d", baseID, n)
			if _, taken := seen[candidate]; !taken {
				id = candidate
				break
			}
		}
	}
	seen[id] = struct{}{}
	return id, id + ".md"
}
