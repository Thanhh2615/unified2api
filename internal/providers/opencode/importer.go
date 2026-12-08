package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"unified2api/internal/fsutil"
	"unified2api/internal/hub"
	opencodeconfig "unified2api/internal/providers/opencode/config"
)

// ImportOpenCode migrates a legacy OpenCode2API directory into Hub's config and target data root
// without mutating SourceDir.
func ImportOpenCode(ctx context.Context, in hub.ProviderImportInput) (hub.ProviderImportOutcome, error) {
	if err := ctx.Err(); err != nil {
		return hub.ProviderImportOutcome{}, err
	}
	sourceDir := strings.TrimSpace(in.SourceDir)
	if sourceDir == "" {
		return hub.ProviderImportOutcome{}, errors.New("opencode source directory is required")
	}
	targetDataDir := strings.TrimSpace(in.TargetDataDir)
	if targetDataDir == "" {
		return hub.ProviderImportOutcome{}, errors.New("target data directory is required")
	}

	sourceConfigPath := filepath.Join(sourceDir, "config.json")
	rawConfig, err := os.ReadFile(sourceConfigPath)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("read %s: %w", sourceConfigPath, err)
	}
	cfg, err := opencodeconfig.DecodeJSONC(rawConfig)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("decode %s: %w", sourceConfigPath, err)
	}

	var authOut *hub.AuthConfig
	if strings.TrimSpace(cfg.WebUI.Username) != "" || strings.TrimSpace(cfg.WebUI.PasswordHash) != "" || cfg.WebUI.Password != "" {
		authOut = &hub.AuthConfig{
			Username:          strings.TrimSpace(cfg.WebUI.Username),
			Password:          cfg.WebUI.Password,
			PasswordHash:      strings.TrimSpace(cfg.WebUI.PasswordHash),
			SessionTTLMinutes: cfg.WebUI.SessionTTLMinutes,
		}
	}

	keysOut := extractImportedAPIKeys(cfg)

	targetProviderDir := filepath.Join(targetDataDir, string(providerID))
	targetSidecarPrefix := filepath.Join(targetProviderDir, "config.json")

	copies, err := collectOpenCodeCopies(sourceDir, targetProviderDir, &cfg)
	if err != nil {
		return hub.ProviderImportOutcome{}, err
	}

	if !in.Force {
		for _, item := range copies {
			if _, statErr := os.Lstat(item.dst); statErr == nil {
				return hub.ProviderImportOutcome{}, fmt.Errorf("%w: target file %s already exists", os.ErrExist, item.dst)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return hub.ProviderImportOutcome{}, fmt.Errorf("inspect %s: %w", item.dst, statErr)
			}
		}
	}

	copiedFiles := make([]string, 0, len(copies))
	for _, item := range copies {
		if err := ctx.Err(); err != nil {
			return hub.ProviderImportOutcome{}, err
		}
		data, err := os.ReadFile(item.src)
		if err != nil {
			return hub.ProviderImportOutcome{}, fmt.Errorf("read %s: %w", item.src, err)
		}
		if err := os.MkdirAll(filepath.Dir(item.dst), 0o755); err != nil {
			return hub.ProviderImportOutcome{}, fmt.Errorf("create %s: %w", filepath.Dir(item.dst), err)
		}
		if err := fsutil.WriteFileAtomic(item.dst, data, true); err != nil {
			return hub.ProviderImportOutcome{}, fmt.Errorf("write %s: %w", item.dst, err)
		}
		copiedFiles = append(copiedFiles, item.dst)
	}

	cfg.ServerKeys = nil
	cfg.ServerKeyMetadata = nil
	cfg.WebUI.Enabled = false
	cfg.WebUI.Password = ""
	cfg.WebUI.PasswordHash = ""

	normalized, err := opencodeconfig.NormalizeEmbedded(targetSidecarPrefix, cfg)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("validate opencode config: %w", err)
	}
	encodedCfg, err := json.Marshal(normalized)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("encode opencode config: %w", err)
	}

	return hub.ProviderImportOutcome{
		Enabled:     true,
		Config:      encodedCfg,
		Auth:        authOut,
		APIKeys:     keysOut,
		CopiedFiles: copiedFiles,
	}, nil
}

type sidecarCopy struct {
	src string
	dst string
}

func collectOpenCodeCopies(sourceDir, targetProviderDir string, cfg *opencodeconfig.Config) ([]sidecarCopy, error) {
	var copies []sidecarCopy
	seenDst := make(map[string]struct{})
	addCopy := func(src, dst string) {
		if _, dup := seenDst[dst]; dup {
			return
		}
		seenDst[dst] = struct{}{}
		copies = append(copies, sidecarCopy{src: src, dst: dst})
	}

	if rawProxyFile := strings.TrimSpace(cfg.ProxyFile); rawProxyFile != "" {
		srcProxy := rawProxyFile
		if !filepath.IsAbs(srcProxy) {
			srcProxy = filepath.Join(sourceDir, srcProxy)
		}
		if info, err := os.Stat(srcProxy); err == nil && !info.IsDir() {
			base := filepath.Base(srcProxy)
			addCopy(srcProxy, filepath.Join(targetProviderDir, base))
			cfg.ProxyFile = base
		}
	}

	staticSidecars := []string{
		"config.json.rotation.json",
		"config.json.models.catalog.json",
		"config.json.models.dev.json",
	}
	for _, name := range staticSidecars {
		src := filepath.Join(sourceDir, name)
		if info, err := os.Stat(src); err == nil && !info.IsDir() {
			addCopy(src, filepath.Join(targetProviderDir, name))
		}
	}

	availMatches, err := filepath.Glob(filepath.Join(sourceDir, "config.json.*.availability.json"))
	if err != nil {
		return nil, fmt.Errorf("glob opencode availability sidecars: %w", err)
	}
	sort.Strings(availMatches)
	for _, src := range availMatches {
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		addCopy(src, filepath.Join(targetProviderDir, filepath.Base(src)))
	}

	return copies, nil
}

func extractImportedAPIKeys(cfg opencodeconfig.Config) []hub.APIKeyRecord {
	if len(cfg.ServerKeys) == 0 {
		return nil
	}
	out := make([]hub.APIKeyRecord, 0, len(cfg.ServerKeys))
	for i, raw := range cfg.ServerKeys {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		fp := opencodeconfig.Fingerprint(key)
		meta, ok := cfg.ServerKeyMetadata[fp]
		if !ok && len(fp) >= 10 {
			meta = cfg.ServerKeyMetadata[fp[:10]]
		}
		name := strings.TrimSpace(meta.Name)
		if name == "" {
			name = fmt.Sprintf("opencode-key-%d", i+1)
		}
		createdAt := ""
		if !meta.CreatedAt.IsZero() {
			createdAt = meta.CreatedAt.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, hub.APIKeyRecord{
			ID:        "oc-" + fp,
			Name:      name,
			Key:       key,
			Scopes:    []string{"*"},
			Enabled:   !meta.Disabled,
			CreatedAt: createdAt,
		})
	}
	return out
}
