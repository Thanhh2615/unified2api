package cmdcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"unified2api/internal/fsutil"
	"unified2api/internal/hub"
	"unified2api/internal/providers/cmdcode/app"
)

// ImportCmdCode migrates a legacy standalone cmdcode2api installation
// (config.yaml + optional usage.json) into unified2api without mutating SourceDir.
func ImportCmdCode(ctx context.Context, in hub.ProviderImportInput) (hub.ProviderImportOutcome, error) {
	if err := ctx.Err(); err != nil {
		return hub.ProviderImportOutcome{}, err
	}
	sourceDir := strings.TrimSpace(in.SourceDir)
	if sourceDir == "" {
		return hub.ProviderImportOutcome{}, errors.New("cmdcode source directory is required")
	}
	targetDataDir := strings.TrimSpace(in.TargetDataDir)
	if targetDataDir == "" {
		return hub.ProviderImportOutcome{}, errors.New("target data directory is required")
	}

	sourceConfigPath := filepath.Join(sourceDir, "config.yaml")
	rawYAML, err := os.ReadFile(sourceConfigPath)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("read %s: %w", sourceConfigPath, err)
	}
	legacy, err := app.ParseLegacyYAML(rawYAML)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("decode %s: %w", sourceConfigPath, err)
	}

	var authOut *hub.AuthConfig
	if pw := strings.TrimSpace(legacy.AdminPassword); pw != "" {
		authOut = &hub.AuthConfig{
			Username: "admin",
			Password: pw,
		}
	}

	keysOut := make([]hub.APIKeyRecord, 0, len(legacy.APIKeys))
	for i, k := range legacy.APIKeys {
		trimmedKey := strings.TrimSpace(k.Key)
		if trimmedKey == "" {
			continue
		}
		name := strings.TrimSpace(k.Name)
		if name == "" {
			name = fmt.Sprintf("cmdcode-key-%d", i+1)
		}
		keysOut = append(keysOut, hub.APIKeyRecord{
			Name:    name,
			Key:     trimmedKey,
			Scopes:  []string{string(providerID)},
			Enabled: k.IsEnabled(),
		})
	}

	const maxUsageImportBytes = 32 << 20
	var copiedFiles []string
	srcUsagePath := filepath.Join(sourceDir, "usage.json")
	if info, statErr := os.Stat(srcUsagePath); statErr == nil && !info.IsDir() {
		dstUsagePath := filepath.Join(targetDataDir, string(providerID), "usage.json")
		sameFile := false
		if dstLstat, dstErr := os.Lstat(dstUsagePath); dstErr == nil {
			if os.SameFile(info, dstLstat) {
				sameFile = true
			} else if !in.Force {
				return hub.ProviderImportOutcome{}, fmt.Errorf("%w: target file %s already exists", os.ErrExist, dstUsagePath)
			} else if dstLstat.Mode()&os.ModeSymlink != 0 {
				return hub.ProviderImportOutcome{}, fmt.Errorf("refusing to overwrite symlink %s", dstUsagePath)
			}
		} else if !errors.Is(dstErr, os.ErrNotExist) {
			return hub.ProviderImportOutcome{}, fmt.Errorf("inspect %s: %w", dstUsagePath, dstErr)
		}
		if !sameFile {
			if info.Size() > maxUsageImportBytes {
				return hub.ProviderImportOutcome{}, fmt.Errorf("%s exceeds max import size (%d bytes)", srcUsagePath, maxUsageImportBytes)
			}
			if in.Force {
				if bakInfo, bakErr := os.Lstat(dstUsagePath + ".bak"); bakErr == nil && bakInfo.Mode()&os.ModeSymlink != 0 {
					return hub.ProviderImportOutcome{}, fmt.Errorf("refusing to write through symlink backup %s.bak", dstUsagePath)
				} else if bakErr != nil && !errors.Is(bakErr, os.ErrNotExist) {
					return hub.ProviderImportOutcome{}, fmt.Errorf("inspect %s.bak: %w", dstUsagePath, bakErr)
				}
			}
			usageBytes, err := os.ReadFile(srcUsagePath)
			if err != nil {
				return hub.ProviderImportOutcome{}, fmt.Errorf("read %s: %w", srcUsagePath, err)
			}
			if len(usageBytes) > maxUsageImportBytes {
				return hub.ProviderImportOutcome{}, fmt.Errorf("%s exceeds max import size (%d bytes)", srcUsagePath, maxUsageImportBytes)
			}
			if !json.Valid(usageBytes) {
				return hub.ProviderImportOutcome{}, fmt.Errorf("invalid JSON in %s", srcUsagePath)
			}
			if err := os.MkdirAll(filepath.Dir(dstUsagePath), 0o755); err != nil {
				return hub.ProviderImportOutcome{}, fmt.Errorf("create %s: %w", filepath.Dir(dstUsagePath), err)
			}
			if err := fsutil.WriteFileAtomic(dstUsagePath, usageBytes, in.Force); err != nil {
				return hub.ProviderImportOutcome{}, fmt.Errorf("write %s: %w", dstUsagePath, err)
			}
			copiedFiles = append(copiedFiles, dstUsagePath)
		}
	}

	excludes := legacy.ExcludeModels
	if excludes == nil {
		excludes = []string{}
	}
	exposed := legacy.ExposeModels
	if exposed == nil {
		exposed = []string{}
	}
	accounts := legacy.CommandCode.Accounts
	if accounts == nil {
		accounts = []app.AccountConfig{}
	}

	persisted := app.NormalizePersistedConfig(app.PersistedConfig{
		BaseURL:                strings.TrimSpace(legacy.CommandCode.BaseURL),
		ZDR:                    strings.TrimSpace(legacy.CommandCode.ZDR),
		MoatCredits:            strings.TrimSpace(legacy.CommandCode.MoatCredits),
		Accounts:               accounts,
		ExcludeModels:          excludes,
		ExposeModels:           exposed,
		NewModelsDefault:       strings.TrimSpace(legacy.NewModelsDefault),
		DisableSessionIdentity: legacy.DisableSessionIdentity,
	})
	validatedBase, err := app.ValidateBaseURL(persisted.BaseURL)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("invalid base_url: %w", err)
	}
	persisted.BaseURL = validatedBase

	encodedCfg, err := json.Marshal(persisted)
	if err != nil {
		return hub.ProviderImportOutcome{}, fmt.Errorf("encode cmdcode config: %w", err)
	}

	return hub.ProviderImportOutcome{
		Enabled:     true,
		Config:      encodedCfg,
		Auth:        authOut,
		APIKeys:     keysOut,
		CopiedFiles: copiedFiles,
	}, nil
}
