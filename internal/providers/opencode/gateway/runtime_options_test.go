package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/telemetry"
)

func TestRuntimeEmbeddedPersistenceHooks(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "runtime")
	seed := prefix + ".seed"
	if err := os.WriteFile(seed, []byte(`{"server_keys":["fixture-local-key"],"anonymous":true,"webui":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(seed)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ServerKeys = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // No upstream background requests are needed to exercise persistence.
	var saved config.Config
	fail := false
	opts := RuntimeOptions{
		SidecarPrefix: prefix,
		Persist: func(next config.Config) error {
			if fail {
				return errors.New("storage unavailable")
			}
			saved = next
			return nil
		},
		Reload: func() (config.Config, error) { return saved, nil },
	}
	ctl, err := RuntimeManagerWithOptions(ctx, opts, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)),
		telemetry.Monitor(), telemetry.LogHub(cfg.Logging.RingSize), config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Shutdown()
	if _, err := ctl.Update(func(c *config.Config) error { c.Listen = "127.0.0.1:8090"; return nil }); err != nil || saved.Listen != "127.0.0.1:8090" {
		t.Fatal("update did not use persistence callback", err)
	}
	fail = true
	if _, err := ctl.Update(func(c *config.Config) error { c.Listen = "127.0.0.1:8091"; return nil }); err == nil || ctl.Config().Listen != "127.0.0.1:8090" {
		t.Fatal("failed persistence activated candidate")
	}
	saved.Listen = "127.0.0.1:8092"
	if _, err := ctl.Reload(); err != nil || ctl.Config().Listen != saved.Listen {
		t.Fatal("reload did not apply callback settings", err)
	}
	if _, err := os.Stat(prefix); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("embedded runtime wrote standalone config")
	}
}
