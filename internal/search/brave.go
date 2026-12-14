package search

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// BraveEndpoint is Brave's web search API root.
const BraveEndpoint = "https://api.search.brave.com/res/v1/web/search"

// BraveBackend queries the Brave Search API.
type BraveBackend struct {
	APIKey  string
	BaseURL string
	Client  *http.Client
}

// NewBraveBackend builds a Brave backend; apiKey may be empty when the backend
// is constructed, because Search reports the missing key explicitly.
func NewBraveBackend(apiKey string, client *http.Client) *BraveBackend {
	return &BraveBackend{APIKey: strings.TrimSpace(apiKey), BaseURL: BraveEndpoint, Client: client}
}

// Name identifies the backend in configuration and error messages.
func (b *BraveBackend) Name() string { return "brave" }

// Search calls GET /res/v1/web/search with the subscription token header.
func (b *BraveBackend) Search(ctx context.Context, req Request) ([]Result, error) {
	if b.APIKey == "" {
		return nil, errMissingKey("brave")
	}
	endpoint, err := url.Parse(b.BaseURL)
	if err != nil {
		return nil, err
	}
	query := endpoint.Query()
	query.Set("q", req.Query)
	query.Set("count", strconv.Itoa(EffectiveMaxResults(req.MaxResults)))
	if freshness := strings.TrimSpace(req.Freshness); freshness != "" {
		query.Set("freshness", freshness)
	}
	endpoint.RawQuery = query.Encode()

	httpReq, err := http.NewRequest(http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("X-Subscription-Token", b.APIKey)

	var decoded struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
				Age         string `json:"age"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := doBackendJSON(ctx, b.Client, httpReq, &decoded); err != nil {
		return nil, err
	}

	out := make([]Result, 0, len(decoded.Web.Results))
	for _, item := range decoded.Web.Results {
		out = append(out, Result{
			Title:       strings.TrimSpace(item.Title),
			URL:         strings.TrimSpace(item.URL),
			Snippet:     strings.TrimSpace(item.Description),
			PublishedAt: strings.TrimSpace(item.Age),
		})
	}
	return out, nil
}
