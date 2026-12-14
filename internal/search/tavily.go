package search

import (
	"context"
	"net/http"
	"strings"
)

// TavilyEndpoint is Tavily's search API.
const TavilyEndpoint = "https://api.tavily.com/search"

// TavilyBackend queries the Tavily search API.
type TavilyBackend struct {
	APIKey  string
	BaseURL string
	Client  *http.Client
}

// NewTavilyBackend builds a Tavily backend.
func NewTavilyBackend(apiKey string, client *http.Client) *TavilyBackend {
	return &TavilyBackend{APIKey: strings.TrimSpace(apiKey), BaseURL: TavilyEndpoint, Client: client}
}

// Name identifies the backend in configuration and error messages.
func (b *TavilyBackend) Name() string { return "tavily" }

// Search calls POST /search with the api_key body field Tavily expects.
func (b *TavilyBackend) Search(ctx context.Context, req Request) ([]Result, error) {
	if b.APIKey == "" {
		return nil, errMissingKey("tavily")
	}
	payload := map[string]any{
		"api_key":      b.APIKey,
		"query":        req.Query,
		"max_results":  EffectiveMaxResults(req.MaxResults),
		"search_depth": "basic",
	}
	httpReq, err := newJSONRequest(http.MethodPost, b.BaseURL, payload)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")

	var decoded struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	if err := doBackendJSON(ctx, b.Client, httpReq, &decoded); err != nil {
		return nil, err
	}

	out := make([]Result, 0, len(decoded.Results))
	for _, item := range decoded.Results {
		out = append(out, Result{
			Title:       strings.TrimSpace(item.Title),
			URL:         strings.TrimSpace(item.URL),
			Snippet:     strings.TrimSpace(item.Content),
			PublishedAt: strings.TrimSpace(item.PublishedDate),
		})
	}
	return out, nil
}
