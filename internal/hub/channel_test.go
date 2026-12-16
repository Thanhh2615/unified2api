package hub

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveReleaseChannelMatrix(t *testing.T) {
	ctx := context.Background()
	ownerGH := func(login string) func(context.Context) string {
		return func(context.Context) string { return login }
	}

	t.Run("source build without stamp defaults to dev without probing", func(t *testing.T) {
		ghCalled := false
		res, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{
			ReleaseRepo: DefaultReleaseRepo,
			DetectGitHubLogin: func(context.Context) string {
				ghCalled = true
				return ""
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Channel != ChannelDev || res.Source != ChannelSourceDefault {
			t.Fatalf("got %+v, want dev/default", res)
		}
		if ghCalled {
			t.Fatal("did not expect gh probe on unstamped source build")
		}
	})

	t.Run("explicit production wins over build stamp and owner match", func(t *testing.T) {
		ghCalled := false
		res, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{
			Explicit:          "production",
			BuildChannel:      "dev",
			ReleaseRepo:       DefaultReleaseRepo,
			DetectGitHubLogin: func(context.Context) string { ghCalled = true; return "Thanhh2615" },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Channel != ChannelProduction || res.Source != ChannelSourceExplicit {
			t.Fatalf("got %+v, want production/explicit", res)
		}
		if ghCalled {
			t.Fatal("explicit production must skip owner probe")
		}
	})

	t.Run("config channel wins over build stamp", func(t *testing.T) {
		res, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{
			Explicit:          "auto",
			ConfigChannel:     "production",
			BuildChannel:      "production",
			ReleaseRepo:       DefaultReleaseRepo,
			DetectGitHubLogin: ownerGH("Thanhh2615"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Channel != ChannelProduction || res.Source != ChannelSourceConfig {
			t.Fatalf("got %+v, want production/config", res)
		}
	})

	t.Run("stamped production downgrades to dev when gh login matches owner case-insensitively", func(t *testing.T) {
		res, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{
			BuildChannel:      "production",
			ReleaseRepo:       DefaultReleaseRepo,
			DetectGitHubLogin: ownerGH("thanhh2615"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Channel != ChannelDev || res.Source != ChannelSourceOwnerGitHub || res.Owner != "thanhh2615" {
			t.Fatalf("got %+v, want dev/owner_github", res)
		}
	})

	t.Run("stamped production stays production when gh returns another user", func(t *testing.T) {
		res, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{
			BuildChannel:      "production",
			ReleaseRepo:       DefaultReleaseRepo,
			DetectGitHubLogin: ownerGH("enduser123"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Channel != ChannelProduction || res.Source != ChannelSourceBuildStamp || res.Owner != "enduser123" {
			t.Fatalf("got %+v, want production/build_stamp with owner enduser123", res)
		}
	})

	t.Run("stamped production stays production when gh is absent or unauthenticated", func(t *testing.T) {
		// Even when running inside a cloned repository whose git origin matches the owner,
		// automatic downgrade must rely strictly on authenticated gh login.
		res, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{
			BuildChannel:      "production",
			ReleaseRepo:       DefaultReleaseRepo,
			DetectGitHubLogin: ownerGH(""),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Channel != ChannelProduction || res.Source != ChannelSourceBuildStamp {
			t.Fatalf("got %+v, want production/build_stamp", res)
		}
	})

	t.Run("rejects invalid channel or release repo", func(t *testing.T) {
		if _, err := ResolveReleaseChannelWithOptions(ctx, ChannelResolveOptions{Explicit: "staging"}); err == nil {
			t.Fatal("expected error for invalid explicit channel")
		}
		if _, err := NormalizeReleaseRepo("https://evil.example/foo/bar"); err == nil {
			t.Fatal("expected error for non-owner/repo string")
		}
		if _, err := NormalizeReleaseRepo("Thanhh2615/unified2api/extra"); err == nil {
			t.Fatal("expected error for extra path segment")
		}
	})
}

func TestResolveReleaseChannelPropagatesErrors(t *testing.T) {
	if _, err := ResolveReleaseChannel("invalid-channel", "production", DefaultReleaseRepo); err == nil {
		t.Fatal("expected ResolveReleaseChannel to return error on invalid explicit channel")
	}
	if _, err := ResolveReleaseChannel("", "production", "https://bad/repo/url"); err == nil {
		t.Fatal("expected ResolveReleaseChannel to return error on invalid release repo")
	}
	ch, err := ResolveReleaseChannel("production", "dev", DefaultReleaseRepo)
	if err != nil || ch != ChannelProduction {
		t.Fatalf("ResolveReleaseChannel(production) = (%q, %v), want (production, nil)", ch, err)
	}
}

func TestParseGitHubHostsActiveUser(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "multi-account github.com keyring format",
			yaml: "github.com:\r\n    git_protocol: https\r\n    users:\r\n        DoDanhThanh:\r\n        Thanhh2615:\r\n    user: Thanhh2615\r\n",
			want: "Thanhh2615",
		},
		{
			name: "quoted user with inline comment",
			yaml: "github.com:\n  user: \"Thanhh2615\" # active\n",
			want: "Thanhh2615",
		},
		{
			name: "enterprise host ignored in favor of github.com",
			yaml: "ghe.internal.local:\n  user: Thanhh2615\ngithub.com:\n  git_protocol: https\n  user: client-user\n",
			want: "client-user",
		},
		{
			name: "nested user key inside users block is ignored",
			yaml: "github.com:\n  users:\n    other:\n      user: Thanhh2615\n  git_protocol: https\n",
			want: "",
		},
		{
			name: "non-github host only returns empty",
			yaml: "ghe.internal.local:\n  user: Thanhh2615\n",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseGitHubHostsActiveUser(tc.yaml); got != tc.want {
				t.Fatalf("parseGitHubHostsActiveUser() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectGitHubLoginFromConfig(t *testing.T) {
	t.Run("reads active github.com user from GH_CONFIG_DIR hosts.yml", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts.yml")
		content := "github.com:\n  users:\n    DoDanhThanh:\n    Thanhh2615:\n  user: Thanhh2615\n"
		if err := os.WriteFile(hostsPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write hosts.yml: %v", err)
		}
		t.Setenv("GH_CONFIG_DIR", dir)
		t.Setenv("GH_TOKEN", "")
		t.Setenv("GITHUB_TOKEN", "")

		if got := detectGitHubLoginFromConfig(); got != "Thanhh2615" {
			t.Fatalf("detectGitHubLoginFromConfig() = %q, want Thanhh2615", got)
		}
	})

	t.Run("returns empty when GH_TOKEN overrides local hosts.yml", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts.yml")
		content := "github.com:\n  user: Thanhh2615\n"
		if err := os.WriteFile(hostsPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write hosts.yml: %v", err)
		}
		t.Setenv("GH_CONFIG_DIR", dir)
		t.Setenv("GH_TOKEN", "ghp_dummy_override")
		t.Setenv("GITHUB_TOKEN", "")

		if got := detectGitHubLoginFromConfig(); got != "" {
			t.Fatalf("detectGitHubLoginFromConfig() = %q, want empty when GH_TOKEN is set", got)
		}
	})
}
