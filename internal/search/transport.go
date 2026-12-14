package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxBackendResponseBytes = 4 << 20
	backendErrorSnippet     = 200
)

// defaultBackendClient is shared by every backend unless a caller injects one.
func defaultBackendClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second}
}

// doBackendJSON executes req and decodes the JSON body into out, converting
// non-2xx answers into bounded, single-line errors.
func doBackendJSON(ctx context.Context, client *http.Client, req *http.Request, out any) error {
	if client == nil {
		client = defaultBackendClient()
	}
	req = req.WithContext(ctx)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBackendResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("upstream status %d: %s", resp.StatusCode, errorSnippet(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("invalid JSON response: %w", err)
	}
	return nil
}

func errorSnippet(body []byte) string {
	cleaned := strings.Join(strings.Fields(string(body)), " ")
	if len(cleaned) > backendErrorSnippet {
		cleaned = cleaned[:backendErrorSnippet] + "..."
	}
	return cleaned
}

func newJSONRequest(method, endpoint string, payload any) (*http.Request, error) {
	if payload == nil {
		return http.NewRequest(method, endpoint, nil)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(method, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func errMissingKey(backend string) error {
	return fmt.Errorf("%s search backend requires an API key", backend)
}
