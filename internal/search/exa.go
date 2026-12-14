package search

import (
	"context"
	"net/http"
	"strings"
)

// ExaEndpoint is Exa's search API.
const ExaEndpoint = "https://api.exa.ai/search"

// ExaBackend queries the Exa semantic search API.
type ExaBackend struct {
	APIKey  string
	BaseURL string
	Client  *http.Client
}

// NewExaBackend builds an Exa backend.
func NewExaBackend(apiKey string, client *http.Client) *ExaBackend {
	return &ExaBackend{APIKey: strings.TrimSpace(apiKey), BaseURL: ExaEndpoint, Client: client}
}

// Name identifies the backend in configuration and error messages.
func (b *ExaBackend) Name() string { return "exa" }

// Search calls POST /search with the x-api-key header and text contents.
func (b *ExaBackend) Search(ctx context.Context, req Request) ([]Result, error) {
	if b.APIKey == "" {
		return nil, errMissingKey("exa")
	}
	payload := map[string]any{
		"query":      req.Query,
		"numResults": EffectiveMaxResults(req.MaxResults),
		"contents": map[string]any{
			"text": map[string]any{"maxCharacters": 500},
		},
	}
	httpReq, err := newJSONRequest(http.MethodPost, b.BaseURL, payload)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("x-api-key", b.APIKey)

	var decoded struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Text          string `json:"text"`
			PublishedDate string `json:"publishedDate"`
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
			Snippet:     strings.TrimSpace(item.Text),
			PublishedAt: strings.TrimSpace(item.PublishedDate),
		})
	}
	return out, nil
}
