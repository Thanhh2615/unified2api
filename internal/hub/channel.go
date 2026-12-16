package hub

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ReleaseChannel selects whether the update checker inspects upstream provider
// repositories ("dev") or published Unified2API GitHub releases ("production").
type ReleaseChannel string

const (
	ChannelDev        ReleaseChannel = "dev"
	ChannelProduction ReleaseChannel = "production"

	// DefaultReleaseRepo is the official GitHub repository publishing Unified2API releases.
	DefaultReleaseRepo = "Thanhh2615/unified2api"

	ownerProbeTimeout = 4 * time.Second
)

// ChannelSource records which rule determined the effective release channel.
type ChannelSource string

const (
	ChannelSourceExplicit    ChannelSource = "explicit"
	ChannelSourceConfig      ChannelSource = "config"
	ChannelSourceOwnerGitHub ChannelSource = "owner_github"
	ChannelSourceBuildStamp  ChannelSource = "build_stamp"
	ChannelSourceDefault     ChannelSource = "default"
)

// ChannelResolution describes the resolved channel and how it was determined.
type ChannelResolution struct {
	Channel ReleaseChannel `json:"channel"`
	Source  ChannelSource  `json:"source"`
	Owner   string         `json:"owner,omitempty"`
}

// ChannelResolveOptions configures explicit overrides, build metadata, and the GitHub CLI
// probe used to detect the repository owner's workstation.
type ChannelResolveOptions struct {
	Explicit          string
	ConfigChannel     string
	BuildChannel      string
	ReleaseRepo       string
	DetectGitHubLogin func(ctx context.Context) string
}

// ParseReleaseChannel parses "", "auto", "dev", or "production".
// When explicit is false, the caller should apply automatic channel resolution.
func ParseReleaseChannel(raw string) (channel ReleaseChannel, explicit bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "", false, nil
	case "dev", "development":
		return ChannelDev, true, nil
	case "production", "prod":
		return ChannelProduction, true, nil
	default:
		return "", false, fmt.Errorf("invalid release channel %q: expected auto, dev, or production", raw)
	}
}

// NormalizeReleaseRepo validates and normalizes an "owner/repo" GitHub slug.
// An empty input resolves to DefaultReleaseRepo.
func NormalizeReleaseRepo(raw string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return DefaultReleaseRepo, nil
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || !isValidGitHubSlugPart(parts[0]) || !isValidGitHubSlugPart(parts[1]) {
		return "", fmt.Errorf("invalid GitHub release_repo %q: expected owner/repo", raw)
	}
	return parts[0] + "/" + parts[1], nil
}

func isValidGitHubSlugPart(s string) bool {
	if s == "" || s == "." || s == ".." || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// ReleaseRepoOwner returns the owner segment of a normalized "owner/repo" slug.
func ReleaseRepoOwner(repo string) string {
	owner, _, _ := strings.Cut(strings.Trim(strings.TrimSpace(repo), "/"), "/")
	return owner
}

// ResolveReleaseChannel applies the default precedence using live CLI probes.
func ResolveReleaseChannel(explicit, buildChannel, releaseRepo string) (ReleaseChannel, error) {
	res, err := ResolveReleaseChannelWithOptions(context.Background(), ChannelResolveOptions{
		Explicit:     explicit,
		BuildChannel: buildChannel,
		ReleaseRepo:  releaseRepo,
	})
	if err != nil {
		return "", err
	}
	return res.Channel, nil
}

// ResolveReleaseChannelWithOptions resolves the update channel according to:
// explicit flag/env > config override > build stamp (with owner downgrade on the maintainer workstation) > dev.
func ResolveReleaseChannelWithOptions(ctx context.Context, opts ChannelResolveOptions) (ChannelResolution, error) {
	if ch, ok, err := ParseReleaseChannel(opts.Explicit); err != nil {
		return ChannelResolution{}, err
	} else if ok {
		return ChannelResolution{Channel: ch, Source: ChannelSourceExplicit}, nil
	}

	if ch, ok, err := ParseReleaseChannel(opts.ConfigChannel); err != nil {
		return ChannelResolution{}, err
	} else if ok {
		return ChannelResolution{Channel: ch, Source: ChannelSourceConfig}, nil
	}

	repo, err := NormalizeReleaseRepo(opts.ReleaseRepo)
	if err != nil {
		return ChannelResolution{}, err
	}
	repoOwner := ReleaseRepoOwner(repo)

	buildCh, buildExplicit, err := ParseReleaseChannel(opts.BuildChannel)
	if err != nil || !buildExplicit || buildCh != ChannelProduction {
		return ChannelResolution{Channel: ChannelDev, Source: ChannelSourceDefault}, nil
	}

	detectGH := opts.DetectGitHubLogin
	if detectGH == nil {
		detectGH = DetectGitHubLogin
	}
	if ghLogin := strings.TrimSpace(detectGH(ctx)); ghLogin != "" {
		if strings.EqualFold(ghLogin, repoOwner) {
			return ChannelResolution{
				Channel: ChannelDev,
				Source:  ChannelSourceOwnerGitHub,
				Owner:   ghLogin,
			}, nil
		}
		return ChannelResolution{
			Channel: ChannelProduction,
			Source:  ChannelSourceBuildStamp,
			Owner:   ghLogin,
		}, nil
	}

	return ChannelResolution{Channel: ChannelProduction, Source: ChannelSourceBuildStamp}, nil
}

// DetectGitHubLogin resolves the active github.com account from the local GitHub CLI
// hosts.yml configuration first (instant and offline-safe) and falls back to
// `gh api user --jq .login` when local config is unavailable or overridden by GH_TOKEN.
func DetectGitHubLogin(ctx context.Context) string {
	if login := detectGitHubLoginFromConfig(); login != "" {
		return login
	}
	return runProbeCommand(ctx, []string{"GH_PROMPT_DISABLED=1"}, "gh", "api", "user", "--jq", ".login")
}

func detectGitHubLoginFromConfig() string {
	if strings.TrimSpace(os.Getenv("GH_TOKEN")) != "" || strings.TrimSpace(os.Getenv("GITHUB_TOKEN")) != "" {
		return ""
	}
	for _, path := range githubCLIHostsCandidates() {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if login := parseGitHubHostsActiveUser(string(raw)); login != "" {
			return login
		}
	}
	return ""
}

func githubCLIHostsCandidates() []string {
	var paths []string
	seen := make(map[string]struct{}, 4)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		cleaned := filepath.Clean(p)
		if _, exists := seen[cleaned]; exists {
			return
		}
		seen[cleaned] = struct{}{}
		paths = append(paths, cleaned)
	}

	if cfgDir := strings.TrimSpace(os.Getenv("GH_CONFIG_DIR")); cfgDir != "" {
		add(filepath.Join(cfgDir, "hosts.yml"))
		return paths
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		add(filepath.Join(xdg, "gh", "hosts.yml"))
	}
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			add(filepath.Join(appData, "GitHub CLI", "hosts.yml"))
		}
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			add(filepath.Join(cfgDir, "GitHub CLI", "hosts.yml"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".config", "gh", "hosts.yml"))
	}
	if runtime.GOOS != "windows" {
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			add(filepath.Join(cfgDir, "gh", "hosts.yml"))
		}
	}
	return paths
}

// parseGitHubHostsActiveUser extracts the active `user` scalar directly under the
// top-level `github.com:` entry in a GitHub CLI hosts.yml file.
func parseGitHubHostsActiveUser(content string) string {
	inGitHub := false
	hostChildIndent := -1

	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == 0 {
			key, _, hasColon := strings.Cut(stripInlineYAMLComment(trimmed), ":")
			if !hasColon {
				inGitHub = false
				continue
			}
			host := strings.Trim(strings.TrimSpace(key), `"'`)
			inGitHub = strings.EqualFold(host, "github.com")
			hostChildIndent = -1
			continue
		}

		if !inGitHub {
			continue
		}
		if hostChildIndent < 0 {
			hostChildIndent = indent
		}
		if indent != hostChildIndent {
			continue
		}

		key, val, hasColon := strings.Cut(trimmed, ":")
		if !hasColon || strings.TrimSpace(key) != "user" {
			continue
		}
		login := strings.Trim(strings.TrimSpace(stripInlineYAMLComment(val)), `"'`)
		if login != "" && isValidGitHubSlugPart(login) {
			return login
		}
	}
	return ""
}

func stripInlineYAMLComment(s string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return s[:i]
			}
		}
	}
	return s
}

func runProbeCommand(ctx context.Context, extraEnv []string, name string, args ...string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, ownerProbeTimeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, name, args...)
	cmd.Stdin = nil
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(out))
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return ""
	}
	return text
}
