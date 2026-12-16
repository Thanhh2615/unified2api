package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type SourceSyncResult struct {
	SourceID string   `json:"source_id"`
	Added    int      `json:"added"`
	Updated  int      `json:"updated"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors,omitempty"`
}

// SyncSource fetches accounts from a configured CPA or Sub2API upstream source and upserts them into SQLite.
func (rt *Runtime) SyncSource(ctx context.Context, src ImportSource) (SourceSyncResult, error) {
	var accounts []Account
	var errs []string
	var err error

	switch src.Kind {
	case SourceKindCPA:
		accounts, errs, err = rt.fetchCPAAccounts(ctx, src)
	case SourceKindSub2API:
		accounts, errs, err = rt.fetchSub2APIAccounts(ctx, src)
	default:
		return SourceSyncResult{}, fmt.Errorf("unsupported source kind %q", src.Kind)
	}

	now := time.Now().UTC()
	res := SourceSyncResult{SourceID: src.ID, Errors: errs, Failed: len(errs)}
	srcLabel := firstNonEmpty(src.Name, src.ID)
	if err != nil {
		src.LastSyncAt = &now
		src.LastSyncError = err.Error()
		_, _ = rt.repo.SaveSource(ctx, src)
		rt.logErrf("[ChatGPT] Source sync failed | Source = %s | Kind = %s | Error = %v", srcLabel, src.Kind, err)
		return res, err
	}

	for _, acct := range accounts {
		_, wasUpdate, uerr := rt.repo.UpsertAccount(ctx, acct)
		if uerr != nil {
			res.Failed++
			res.Errors = append(res.Errors, uerr.Error())
			continue
		}
		if wasUpdate {
			res.Updated++
		} else {
			res.Added++
		}
	}

	src.LastSyncAt = &now
	src.LastSyncAdded = res.Added
	if len(res.Errors) > 0 {
		src.LastSyncError = strings.Join(res.Errors[:min(3, len(res.Errors))], "; ")
		rt.logWarnf("[ChatGPT] Source synced with warnings | Source = %s | Added = %d | Updated = %d | Failed = %d", srcLabel, res.Added, res.Updated, res.Failed)
	} else {
		src.LastSyncError = ""
		rt.logf("[ChatGPT] Source synced | Source = %s | Added = %d | Updated = %d | Failed = %d", srcLabel, res.Added, res.Updated, res.Failed)
	}
	_, _ = rt.repo.SaveSource(ctx, src)
	rt.notifySecretsChanged()
	return res, nil
}

func (rt *Runtime) fetchCPAAccounts(ctx context.Context, src ImportSource) ([]Account, []string, error) {
	client := rt.proxy.HTTPClient("")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.BaseURL+"/v0/management/auth-files", nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+src.SecretKey)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("cpa list failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("cpa list returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Files []map[string]any `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, nil, err
	}

	var out []Account
	var errs []string
	for _, f := range payload.Files {
		name := strField(f, "name")
		if name == "" {
			continue
		}
		dlURL := src.BaseURL + "/v0/management/auth-files/download?" + url.Values{"name": {name}}.Encode()
		dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if err != nil {
			errs = append(errs, name+": "+err.Error())
			continue
		}
		dlReq.Header.Set("Authorization", "Bearer "+src.SecretKey)
		dlResp, err := client.Do(dlReq)
		if err != nil {
			errs = append(errs, name+": "+err.Error())
			continue
		}
		var item map[string]any
		decodeErr := json.NewDecoder(io.LimitReader(dlResp.Body, 1<<20)).Decode(&item)
		status := dlResp.StatusCode
		dlResp.Body.Close()
		if status < 200 || status >= 300 || decodeErr != nil {
			errs = append(errs, fmt.Sprintf("%s: HTTP %d", name, status))
			continue
		}
		acct, perr := parseAccountObject(item)
		if perr != nil {
			errs = append(errs, name+": "+perr.Error())
			continue
		}
		out = append(out, acct)
	}
	return out, errs, nil
}

func (rt *Runtime) fetchSub2APIAccounts(ctx context.Context, src ImportSource) ([]Account, []string, error) {
	headers, err := rt.sub2APIHeaders(ctx, src)
	if err != nil {
		return nil, nil, err
	}
	client := rt.proxy.HTTPClient("")
	params := url.Values{
		"platform":  {"openai"},
		"type":      {"oauth"},
		"page":      {"1"},
		"page_size": {"100"},
	}
	if src.GroupID != "" {
		params.Set("group", src.GroupID)
	}

	var ids []string
	for page := 1; page <= 20; page++ {
		params.Set("page", strconv.Itoa(page))
		listURL := src.BaseURL + "/api/v1/admin/accounts?" + params.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return nil, nil, err
		}
		for k, vals := range headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("sub2api list failed: %w", err)
		}
		var payload map[string]any
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload)
		status := resp.StatusCode
		resp.Body.Close()
		if status < 200 || status >= 300 || decodeErr != nil {
			return nil, nil, fmt.Errorf("sub2api list returned HTTP %d", status)
		}
		items, total := extractPagedItems(payload)
		for _, item := range items {
			if id := fmt.Sprint(item["id"]); id != "" && id != "<nil>" {
				ids = append(ids, id)
			}
		}
		if len(items) == 0 || len(ids) >= total {
			break
		}
	}
	if len(ids) == 0 {
		return nil, nil, nil
	}

	var out []Account
	var errs []string
	const batchSize = 50
	for i := 0; i < len(ids); i += batchSize {
		end := min(i+batchSize, len(ids))
		exportURL := src.BaseURL + "/api/v1/admin/accounts/data?" + url.Values{
			"ids":      {strings.Join(ids[i:end], ",")},
			"timezone": {"UTC"},
		}.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, exportURL, nil)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		for k, vals := range headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		var payload map[string]any
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload)
		status := resp.StatusCode
		resp.Body.Close()
		if status < 200 || status >= 300 || decodeErr != nil {
			errs = append(errs, fmt.Sprintf("export batch HTTP %d", status))
			continue
		}
		if data, ok := payload["data"].(map[string]any); ok {
			payload = data
		}
		rawList, _ := payload["accounts"].([]any)
		for _, raw := range rawList {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			acct, perr := parseAccountObject(m)
			if perr != nil {
				errs = append(errs, perr.Error())
				continue
			}
			out = append(out, acct)
		}
	}
	return out, errs, nil
}

func (rt *Runtime) sub2APIHeaders(ctx context.Context, src ImportSource) (http.Header, error) {
	headers := http.Header{"Accept": {"application/json"}}
	if src.APIKey != "" {
		headers.Set("x-api-key", src.APIKey)
		return headers, nil
	}
	if src.Email == "" || src.Password == "" {
		return nil, errors.New("sub2api source requires api_key or email+password")
	}
	raw, _ := json.Marshal(map[string]string{"email": src.Email, "password": src.Password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, src.BaseURL+"/api/v1/auth/login", strings.NewReader(string(raw)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := rt.proxy.HTTPClient("").Do(req)
	if err != nil {
		return nil, fmt.Errorf("sub2api login failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("sub2api login returned HTTP %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&body); err != nil {
		return nil, err
	}
	if data, ok := body["data"].(map[string]any); ok {
		body = data
	}
	token := strField(body, "access_token")
	if token == "" {
		return nil, errors.New("sub2api login returned empty access_token")
	}
	headers.Set("Authorization", "Bearer "+token)
	return headers, nil
}

func extractPagedItems(payload map[string]any) ([]map[string]any, int) {
	if data, ok := payload["data"].(map[string]any); ok {
		payload = data
	}
	for _, key := range []string{"items", "data", "list"} {
		arr, ok := payload[key].([]any)
		if !ok {
			continue
		}
		items := make([]map[string]any, 0, len(arr))
		for _, raw := range arr {
			if m, ok := raw.(map[string]any); ok {
				items = append(items, m)
			}
		}
		total := len(items)
		if n, ok := payload["total"].(float64); ok && int(n) > total {
			total = int(n)
		}
		return items, total
	}
	return nil, 0
}
