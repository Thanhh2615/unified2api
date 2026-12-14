package freekit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCatalogCachePersistsAndReloads(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "freekit", ProviderNvidiaNIM+"_catalog.json")
	store := NewCatalogStoreWithCache(ProviderNvidiaNIM, cachePath)

	refreshed := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	store.MergeUpstream([]ModelEntry{
		{ID: "nvidia/nemotron-3-ultra-550b-a55b", Name: "Upstream Nemotron", Free: true},
		{ID: "acme/experimental-chat", Name: "Experimental"},
	}, refreshed)

	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("catalog cache not written: %v", err)
	}
	dirEntries, err := os.ReadDir(filepath.Dir(cachePath))
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	for _, entry := range dirEntries {
		if strings.HasPrefix(entry.Name(), ".catalog-") {
			t.Fatalf("atomic write left a temp file behind: %s", entry.Name())
		}
	}

	reloaded := NewCatalogStoreWithCache(ProviderNvidiaNIM, cachePath)
	got, ok := reloaded.Lookup("nvidia/nemotron-3-ultra-550b-a55b")
	if !ok {
		t.Fatal("synced model missing after reload")
	}
	if got.Name != "Upstream Nemotron" {
		t.Fatalf("reloaded name = %q, want the upstream name", got.Name)
	}
	if got.RateLimitHint == "" || got.ContextWindow == 0 {
		t.Fatalf("curated metadata lost on reload: %+v", got)
	}
	if !got.Free {
		t.Fatal("reloaded model lost Free=true")
	}
	if _, ok := reloaded.Lookup("acme/experimental-chat"); !ok {
		t.Fatal("upstream-only model missing after reload")
	}
	if !reloaded.LastRefreshed().Equal(refreshed) {
		t.Fatalf("LastRefreshed = %v, want %v", reloaded.LastRefreshed(), refreshed)
	}
	if _, ok := reloaded.Lookup("meta/llama-3.3-70b-instruct"); ok {
		t.Fatal("a synced catalog must replace the curated seeds on reload")
	}
}

func TestCatalogCacheIgnoresCorruptFile(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), ProviderNvidiaNIM+"_catalog.json")
	if err := os.WriteFile(cachePath, []byte("{not valid json"), 0o600); err != nil {
		t.Fatalf("write corrupt cache: %v", err)
	}
	store := NewCatalogStoreWithCache(ProviderNvidiaNIM, cachePath)
	if _, ok := store.Lookup("nvidia/nemotron-3-ultra-550b-a55b"); !ok {
		t.Fatal("corrupt cache must fall back to the curated seed catalog")
	}
}

func TestCatalogCacheWriteFailureIsNonFatal(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	store := NewCatalogStoreWithCache(ProviderNvidiaNIM, filepath.Join(blocker, ProviderNvidiaNIM+"_catalog.json"))
	store.MergeUpstream([]ModelEntry{{ID: "acme/chat-1", Name: "Chat"}}, time.Now())
	if _, ok := store.Lookup("acme/chat-1"); !ok {
		t.Fatal("in-memory merge must survive an unwritable cache path")
	}
}

func TestExposedModelsOverrideFilteredNonChatCatalog(t *testing.T) {
	store := NewCatalogStore(ProviderNvidiaNIM)
	if store.HandlesModel("nvidia/nv-embed-v1", ProviderConfig{}) {
		t.Fatal("non-chat NIM models must not resolve from the seeded catalog")
	}
	cfg := ProviderConfig{ExposedModels: []string{"nvidia/nv-embed-v1"}}
	resolved, ok := store.ResolveModel("nvidia/nv-embed-v1", cfg)
	if !ok || resolved != "nvidia/nv-embed-v1" {
		t.Fatalf("explicit exposed_models override = (%q, %v), want the raw id", resolved, ok)
	}
}

func TestMergePreservesTaskFromUpstream(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), ProviderNvidiaNIM+"_catalog.json")
	store := NewCatalogStoreWithCache(ProviderNvidiaNIM, cachePath)

	store.MergeUpstream([]ModelEntry{
		{ID: "nvidia/nv-embed-v1", Task: TaskEmbedding},
		{ID: "nvidia/llama-3.3-nemotron-super-49b-v1.5"},
	}, time.Now())

	embed, ok := store.Lookup("nvidia/nv-embed-v1")
	if !ok {
		t.Fatal("embedding model missing after merge")
	}
	if embed.Task != TaskEmbedding {
		t.Fatalf("Task = %q, want %q", embed.Task, TaskEmbedding)
	}
	if embed.IsChat() {
		t.Fatal("embedding model must not report IsChat")
	}

	chat, ok := store.Lookup("nvidia/llama-3.3-nemotron-super-49b-v1.5")
	if !ok {
		t.Fatal("chat model missing after merge")
	}
	if !chat.IsChat() {
		t.Fatalf("chat model with empty Task must report IsChat, got Task=%q", chat.Task)
	}
}
