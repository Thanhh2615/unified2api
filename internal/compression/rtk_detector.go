package compression

import (
	"regexp"
	"strings"
)

// CommandDetection captures the detected shell command, tool category, and confidence score.
type CommandDetection struct {
	Type            string   `json:"type"`
	Command         string   `json:"command,omitempty"`
	Confidence      float64  `json:"confidence"`
	Category        string   `json:"category"`
	MatchedPatterns []string `json:"matched_patterns,omitempty"`
}

type commandDetectorSpec struct {
	typeName        string
	category        string
	commandPatterns []*regexp.Regexp
	contentPatterns []*regexp.Regexp
}

var (
	rtkCommandPrefixes = []string{
		"git",
		"make",
		"gradle",
		"gradlew",
		"dotnet",
		"terraform",
		"tofu",
		"opentofu",
		"systemctl",
		"npm",
		"pnpm",
		"yarn",
		"vitest",
		"jest",
		"pytest",
		"phpunit",
		"vendor/bin/phpunit",
		"python",
		"go",
		"cargo",
		"tsc",
		"eslint",
		"webpack",
		"vite",
		"biome",
		"prettier",
		"turbo",
		"nx",
		"playwright",
		"ruff",
		"mypy",
		"pip",
		"uv",
		"poetry",
		"golangci-lint",
		"bundle",
		"rubocop",
		"kubectl",
		"composer",
		"gh",
		"docker",
		"docker-compose",
		"aws",
		"gcloud",
		"ssh",
		"rsync",
		"curl",
		"wget",
		"ls",
		"find",
		"grep",
		"rg",
		"ag",
		"ps",
		"df",
		"du",
	}

	reRtkCommandPrefix = regexp.MustCompile(`^(?:` + strings.Join(rtkCommandPrefixes, `|`) + `)\b`)
	reRtkPromptPrefix  = regexp.MustCompile(`^\$\s+`)

	reRtkStackOrErrorPatterns = []*regexp.Regexp{
		regexp.MustCompile(`Error:`),
		regexp.MustCompile(`Exception:`),
		regexp.MustCompile(`Traceback \(most recent call last\):`),
		regexp.MustCompile(`(?m)^panic: `),
		regexp.MustCompile(`(?m)^thread '[^']+' panicked at`),
		regexp.MustCompile(`(?m)^\s+at\s+\S+\s+\(.+:\d+:\d+\)`),
	}

	rtkDetectors = []commandDetectorSpec{
		{
			typeName:        "git-status",
			category:        "git",
			commandPatterns: mustCompileAll(`(?i)^git\s+status\b`),
			contentPatterns: mustCompileAll(
				`(?m)^On branch `,
				`(?m)^Changes (?:not staged|to be committed)`,
				`(?m)^Untracked files:`,
			),
		},
		{
			typeName:        "git-branch",
			category:        "git",
			commandPatterns: mustCompileAll(`(?i)^git\s+branch\b`, `(?i)^git\s+checkout\b`, `(?i)^git\s+switch\b`),
			contentPatterns: mustCompileAll(
				`(?m)^\*\s+\S+`,
				`(?i)Switched to (?:a new )?branch`,
				`(?i)Already on ['"][^'"]+['"]`,
			),
		},
		{
			typeName:        "git-diff",
			category:        "git",
			commandPatterns: mustCompileAll(`(?i)^git\s+diff\b`, `(?i)^git\s+show\b`),
			contentPatterns: mustCompileAll(
				`(?m)^diff --git `,
				`(?m)^@@\s+-\d+,\d+\s+\+\d+,\d+\s+@@`,
			),
		},
		{
			typeName:        "git-log",
			category:        "git",
			commandPatterns: mustCompileAll(`(?i)^git\s+log\b`),
			contentPatterns: mustCompileAll(`(?m)^commit [0-9a-f]{7,40}`, `(?m)^Author: `),
		},
		{
			typeName:        "make",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^make\b`),
			contentPatterns: mustCompileAll(`(?m)^make\[\d+\]: (?:Entering|Leaving) directory`, `make: \*\*\* `),
		},
		{
			typeName:        "gradle",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^(?:gradle|gradlew|\./gradlew)\b`),
			contentPatterns: mustCompileAll(`(?m)^> Task :`, `(?m)^BUILD (?:SUCCESSFUL|FAILED)\b`),
		},
		{
			typeName:        "dotnet",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^dotnet\s+(?:build|test|run|restore|publish|pack|msbuild)\b`, `(?i)^dotnet\b`),
			contentPatterns: mustCompileAll(`(?m)^Build (?:succeeded|FAILED)\b`, `(?m)\b(?:error|warning) CS\d+\b`),
		},
		{
			typeName:        "terraform-plan",
			category:        "infra",
			commandPatterns: mustCompileAll(`(?i)^terraform\s+plan\b`),
			contentPatterns: mustCompileAll(`Terraform will perform the following actions:`, `(?i)Plan: \d+ to add`),
		},
		{
			typeName:        "tofu-plan",
			category:        "infra",
			commandPatterns: mustCompileAll(`(?i)^(?:tofu|opentofu)\s+plan\b`),
			contentPatterns: mustCompileAll(`OpenTofu will perform the following actions:`, `(?i)Plan: \d+ to add`),
		},
		{
			typeName:        "systemctl-status",
			category:        "infra",
			commandPatterns: mustCompileAll(`(?i)^systemctl\s+status\b`),
			contentPatterns: mustCompileAll(`(?m)^\s*Loaded:\s+`, `(?m)^\s*Active:\s+`, `(?m)^●\s+\S+\.service`),
		},
		{
			typeName:        "test-vitest",
			category:        "test",
			commandPatterns: mustCompileAll(`(?i)^vitest\b`, `(?i)^npm\s+(?:run\s+)?test:vitest\b`),
			contentPatterns: mustCompileAll(`(?i)\bvitest\b`, `(?m)^ ✓ `, `(?m)^ ❯ `, `(?i)Test Files\s+\d+\s+(?:passed|failed)`),
		},
		{
			// Ahead of test-jest: PHPUnit's "Tests: N, Assertions: N" also satisfies Jest's `Tests:\s+\d+`.
			typeName: "test-phpunit",
			category: "test",
			commandPatterns: mustCompileAll(
				`(?i)^(?:php\s+)?(?:\./)?(?:vendor/bin/)?phpunit\b`,
				`(?i)^php\s+artisan\s+test\b`,
				`(?i)^composer\s+(?:run(?:-script)?\s+)?test\b`,
			),
			contentPatterns: mustCompileAll(
				`(?m)^PHPUnit \d+\.\d+`,
				`(?m)^Tests: \d+, Assertions: \d+`,
				`(?m)^OK \(\d+ tests?, \d+ assertions?\)`,
				`(?m)^(?:FAILURES|ERRORS)!$`,
			),
		},
		{
			typeName:        "test-jest",
			category:        "test",
			commandPatterns: mustCompileAll(`(?i)^jest\b`, `(?i)^npm\s+(?:run\s+)?test\b`),
			contentPatterns: mustCompileAll(`(?i)Test Suites:\s+\d+`, `(?i)Tests:\s+\d+`, `(?m)^PASS\s+`, `(?m)^FAIL\s+`),
		},
		{
			typeName:        "test-pytest",
			category:        "test",
			commandPatterns: mustCompileAll(`(?i)^pytest\b`, `(?i)^python\s+-m\s+pytest\b`),
			contentPatterns: mustCompileAll(`(?i)=+\s+(?:\d+\s+)?(?:passed|failed|errors?)`, `(?m)^E\s+`, `(?m)^FAILED `),
		},
		{
			typeName:        "test-cargo",
			category:        "test",
			commandPatterns: mustCompileAll(`(?i)^cargo\s+test\b`, `(?i)^cargo\s+nextest\b`),
			contentPatterns: mustCompileAll(
				`(?m)^running \d+ tests?`,
				`(?m)^test\s+[\w:.-]+\s+\.\.\.\s+(?:ok|FAILED|ignored)`,
				`(?i)test result:\s+(?:ok|FAILED)`,
			),
		},
		{
			typeName:        "test-go",
			category:        "test",
			commandPatterns: mustCompileAll(`(?i)^go\s+test\b`),
			contentPatterns: mustCompileAll(`(?m)^(?:ok|FAIL)\s+[\w./-]+\s+[\d.]+s`, `(?m)^--- FAIL: `, `(?m)^panic: `),
		},
		{
			typeName:        "build-typescript",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^tsc\b`, `(?i)^npm\s+run\s+typecheck\b`),
			contentPatterns: mustCompileAll(`TS\d{4}:`, `(?i)error TS\d{4}`),
		},
		{
			typeName:        "build-eslint",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^eslint\b`, `(?i)^npm\s+run\s+lint\b`),
			contentPatterns: mustCompileAll(`\s+\d+:\d+\s+(?:error|warning)\s+`, `✖\s+\d+\s+problems?`),
		},
		{
			typeName:        "build-webpack",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^webpack\b`, `(?i)^npx\s+webpack\b`, `(?i)^npm\s+run\s+build:webpack\b`),
			contentPatterns: mustCompileAll(`(?i)webpack\s+\d`, `(?i)compiled (?:successfully|with \d+ errors?)`, `(?i)asset .+\.js`),
		},
		{
			typeName:        "build-vite",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^vite\s+build\b`, `(?i)^npm\s+run\s+build\b`, `(?i)^pnpm\s+build\b`),
			contentPatterns: mustCompileAll(`(?i)vite v[\d.]+`, `(?i)✓ built in`, `(?i)transforming \(\d+\)`),
		},
		{
			typeName:        "biome",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^biome\b`, `(?i)^npx\s+biome\b`),
			contentPatterns: mustCompileAll(`lint/[A-Za-z0-9/.-]+`, `(?i)Checked \d+ files? in`),
		},
		{
			typeName:        "prettier",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^prettier\b`, `(?i)^npx\s+prettier\b`),
			contentPatterns: mustCompileAll(`(?m)^Checking formatting\.\.\.`, `(?i)Code style issues found`),
		},
		{
			typeName:        "turbo",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^turbo\b`, `(?i)^npx\s+turbo\b`),
			contentPatterns: mustCompileAll(`(?m)^• Packages in scope:`, `(?m)^Tasks:\s+\d+\s+successful`),
		},
		{
			typeName:        "nx",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^nx\b`, `(?i)^npx\s+nx\b`),
			contentPatterns: mustCompileAll(`(?m)^NX\s+`, `(?m)^> nx run `),
		},
		{
			typeName:        "playwright",
			category:        "test",
			commandPatterns: mustCompileAll(`(?i)^playwright\s+test\b`, `(?i)^npx\s+playwright\s+test\b`),
			contentPatterns: mustCompileAll(`(?i)Running \d+ tests? using \d+ workers?`, `(?m)^\s+\d+ failed`),
		},
		{
			typeName:        "npm-install",
			category:        "package",
			commandPatterns: mustCompileAll(`(?i)^(?:npm|pnpm|yarn)\s+(?:install|add|update)\b`),
			contentPatterns: mustCompileAll(`(?i)added \d+ packages`, `(?i)packages are looking for funding`, `(?i)audited \d+ packages`),
		},
		{
			typeName:        "npm-audit",
			category:        "package",
			commandPatterns: mustCompileAll(`(?i)^(?:npm|pnpm|yarn)\s+audit\b`),
			contentPatterns: mustCompileAll(`(?i)found \d+ vulnerabilities`, `(?i)\b(?:low|moderate|high|critical)\b`),
		},
		{
			typeName:        "ruff",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^ruff\b`, `(?i)^uv\s+run\s+ruff\b`),
			contentPatterns: mustCompileAll(`(?m)^[\w./-]+\.py:\d+:\d+:\s+[A-Z]\d+`, `(?i)Found \d+ errors?\.`),
		},
		{
			typeName:        "mypy",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^mypy\b`, `(?i)^python\s+-m\s+mypy\b`),
			contentPatterns: mustCompileAll(`(?m)^[\w./-]+\.py:\d+:\s+error:`, `(?i)Found \d+ errors? in \d+ files?`),
		},
		{
			typeName:        "pip",
			category:        "package",
			commandPatterns: mustCompileAll(`(?i)^pip\s+(?:install|download|uninstall)\b`, `(?i)^python\s+-m\s+pip\b`),
			contentPatterns: mustCompileAll(`(?m)^Collecting `, `(?m)^Successfully installed `),
		},
		{
			typeName:        "uv-sync",
			category:        "package",
			commandPatterns: mustCompileAll(`(?i)^uv\s+sync\b`, `(?i)^uv\s+pip\s+install\b`),
			contentPatterns: mustCompileAll(`(?m)^Resolved \d+ packages?`, `(?m)^Installed \d+ packages?`),
		},
		{
			typeName:        "poetry-install",
			category:        "package",
			commandPatterns: mustCompileAll(`(?i)^poetry\s+install\b`),
			contentPatterns: mustCompileAll(`(?m)^Installing dependencies from lock file`, `(?m)^Package operations:`),
		},
		{
			typeName:        "golangci-lint",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^golangci-lint\b`),
			contentPatterns: mustCompileAll(`(?m)^[\w./-]+\.go:\d+:\d+:`, `(?m)^\d+ issues?:`),
		},
		{
			typeName:        "bundle-install",
			category:        "package",
			commandPatterns: mustCompileAll(`(?i)^bundle\s+install\b`),
			contentPatterns: mustCompileAll(`(?m)^Fetching gem metadata from `, `(?m)^Bundle complete!`),
		},
		{
			typeName:        "rubocop",
			category:        "build",
			commandPatterns: mustCompileAll(`(?i)^rubocop\b`, `(?i)^bundle\s+exec\s+rubocop\b`),
			contentPatterns: mustCompileAll(`(?m)^Inspecting \d+ files`, `(?m)^[\w./-]+\.rb:\d+:\d+:\s+[A-Z]:`),
		},
		{
			typeName:        "docker-ps",
			category:        "docker",
			commandPatterns: mustCompileAll(`(?i)^docker\s+ps\b`),
			contentPatterns: mustCompileAll(`(?m)^CONTAINER ID\s+IMAGE\s+COMMAND`),
		},
		{
			// Explicit docker-build detector placed ahead of docker-logs so `docker build` /
			// `docker buildx build` is never shadowed by docker-logs content probes.
			typeName: "docker-build",
			category: "docker",
			commandPatterns: mustCompileAll(
				`(?i)^docker\s+(?:build|buildx\s+build)\b`,
				`(?i)^(?:docker\s+compose|docker-compose)\s+build\b`,
			),
			contentPatterns: mustCompileAll(
				`Successfully built \w+`,
				`Successfully tagged \S+`,
				`writing image sha256:`,
				`(?m)^Step \d+/\d+ :`,
				`failed to solve`,
				`(?m)^#\d+\s+\[[^\]]+\]\s+(?:FROM|RUN|COPY|WORKDIR|ENV|ADD)\b`,
			),
		},
		{
			typeName:        "docker-logs",
			category:        "docker",
			commandPatterns: mustCompileAll(`(?i)^docker\s+logs\b`, `(?i)^docker\s+compose\s+logs\b`),
			contentPatterns: mustCompileAll(
				`(?m)^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}`,
				`\b(?:ERROR|WARN|INFO)\b`,
				`(?m)^Attaching to `,
			),
		},
		{
			typeName:        "aws",
			category:        "cloud",
			commandPatterns: mustCompileAll(`(?i)^aws\b`),
			contentPatterns: mustCompileAll(`An error occurred \([A-Za-z0-9]+\) when calling`, `(?m)^(?:upload|download): `),
		},
		{
			typeName:        "gcloud",
			category:        "cloud",
			commandPatterns: mustCompileAll(`(?i)^gcloud\b`),
			contentPatterns: mustCompileAll(`(?m)^ERROR: \(gcloud\.`, `(?m)^Updated property \[`),
		},
		{
			typeName:        "ssh",
			category:        "cloud",
			commandPatterns: mustCompileAll(`(?i)^ssh\b`),
			contentPatterns: mustCompileAll(`Permission denied \(`, `Host key verification failed`, `Connection timed out`),
		},
		{
			typeName:        "rsync",
			category:        "cloud",
			commandPatterns: mustCompileAll(`(?i)^rsync\b`),
			contentPatterns: mustCompileAll(`(?m)^sending incremental file list`, `(?m)^rsync error:`),
		},
		{
			typeName:        "curl",
			category:        "cloud",
			commandPatterns: mustCompileAll(`(?i)^curl\b`),
			contentPatterns: mustCompileAll(`curl: \(\d+\)`, `(?m)^HTTP/\d(?:\.\d)? \d{3}`),
		},
		{
			typeName:        "wget",
			category:        "cloud",
			commandPatterns: mustCompileAll(`(?i)^wget\b`),
			contentPatterns: mustCompileAll(`(?m)^--\d{4}-\d{2}-\d{2}`, `(?m)^ERROR \d{3}:`),
		},
		{
			typeName:        "json-output",
			category:        "generic",
			commandPatterns: mustCompileAll(`(?i)^jq\b`, `(?i)^cat\s+.*\.json\b`),
			contentPatterns: mustCompileAll(`^\s*[\[{][\s\S]*[\]}]\s*$`),
		},
		{
			typeName:        "shell-ls",
			category:        "shell",
			commandPatterns: mustCompileAll(`(?i)^ls(?:\s+-[A-Za-z]+)?\b`),
			contentPatterns: mustCompileAll(`(?m)^total \d+`, `(?m)^\S+\s+\S+\s+\d+\s+\w+\s+\d{1,2}\s+`),
		},
		{
			typeName:        "shell-find",
			category:        "shell",
			commandPatterns: mustCompileAll(`(?i)^find\b`),
			contentPatterns: mustCompileAll(`(?m)^(?:\.{1,2}|/|[\w.-]+/).+`),
		},
		{
			typeName:        "shell-grep",
			category:        "shell",
			commandPatterns: mustCompileAll(`(?i)^(?:grep|rg|ag)\b`),
			contentPatterns: mustCompileAll(
				`(?m)^[\w./-]+\.(?:ts|tsx|js|jsx|py|go|rs|java|rb|md|json|ya?ml|txt):\d*:`,
				`(?m)^[\w./-]+/[\w./-]+:\d*:`,
			),
		},
		{
			typeName:        "shell-ps",
			category:        "shell",
			commandPatterns: mustCompileAll(`(?i)^ps\b`),
			contentPatterns: mustCompileAll(`(?m)^(?:USER\s+PID|\s*PID\s+)`),
		},
		{
			typeName:        "shell-df",
			category:        "shell",
			commandPatterns: mustCompileAll(`(?i)^df\b`),
			contentPatterns: mustCompileAll(`(?m)^Filesystem\s+.*Use%`),
		},
		{
			typeName:        "shell-du",
			category:        "shell",
			commandPatterns: mustCompileAll(`(?i)^du\b`),
			contentPatterns: mustCompileAll(`(?m)^\d+(?:\.\d+)?[KMGTP]?\s+\S+`),
		},
		{
			typeName: "error-stacktrace",
			category: "generic",
			contentPatterns: mustCompileAll(
				`Traceback \(most recent call last\):`,
				`(?m)^\s+at\s+\S+\s+\(.+:\d+:\d+\)`,
				`(?m)^panic: `,
				`(?m)^thread '[^']+' panicked at`,
			),
		},
		{
			typeName:        "generic-error",
			category:        "generic",
			contentPatterns: mustCompileAll(`Error:`, `Exception:`, `Traceback \(most recent call last\):`),
		},
	}
)

func mustCompileAll(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		out = append(out, regexp.MustCompile(p))
	}
	return out
}

// SplitCompositeCommand performs an O(n) char-by-char split on top-level &&, ||, and ;
// separators outside single quotes, double quotes, backticks, $(...), and (...), returning
// the last non-empty trimmed command segment.
func SplitCompositeCommand(cmd string) string {
	if cmd == "" {
		return ""
	}

	var segments []string
	current := 0
	depth := 0
	inSingle := false
	inDouble := false
	inBacktick := false
	var doubleDepthStack []int

	push := func(end int) {
		segments = append(segments, cmd[current:end])
	}

	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]

		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inBacktick {
			if ch == '\\' && i+1 < len(cmd) {
				i++
				continue
			}
			if ch == '`' {
				inBacktick = false
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < len(cmd) {
				i++
				continue
			}
			if ch == '"' {
				inDouble = false
				continue
			}
			if ch == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
				doubleDepthStack = append(doubleDepthStack, depth)
				inDouble = false
				depth++
				i++
			}
			continue
		}
		if depth > 0 {
			switch ch {
			case '\\':
				if i+1 < len(cmd) {
					i++
				}
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '`':
				inBacktick = true
			case '(':
				depth++
			case ')':
				depth--
				if len(doubleDepthStack) > 0 && depth == doubleDepthStack[len(doubleDepthStack)-1] {
					doubleDepthStack = doubleDepthStack[:len(doubleDepthStack)-1]
					inDouble = true
				}
			}
			continue
		}

		switch ch {
		case '\\':
			if i+1 < len(cmd) {
				i++
			}
			continue
		case '\'':
			inSingle = true
			continue
		case '"':
			inDouble = true
			continue
		case '`':
			inBacktick = true
			continue
		case '$':
			if i+1 < len(cmd) && cmd[i+1] == '(' {
				depth++
				i++
				continue
			}
		case '(':
			depth++
			continue
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				push(i)
				i++
				current = i + 1
				continue
			}
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				push(i)
				i++
				current = i + 1
				continue
			}
		case ';':
			push(i)
			current = i + 1
			continue
		}
	}

	push(len(cmd))

	if len(segments) == 1 {
		return strings.TrimSpace(cmd)
	}

	for i := len(segments) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(segments[i])
		if trimmed != "" {
			return trimmed
		}
	}

	return strings.TrimSpace(cmd)
}

// DetectCommandFromText scans the first 4 lines of text, strips any leading "$ " shell prompt,
// splits composite commands, matches recognized CLI command prefixes, and returns the command.
func DetectCommandFromText(text string) string {
	lines := firstNLines(text, 4)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		trimmed = reRtkPromptPrefix.ReplaceAllString(trimmed, "")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == "" {
			continue
		}
		if reRtkCommandPrefix.MatchString(trimmed) {
			return SplitCompositeCommand(trimmed)
		}
		if seg := SplitCompositeCommand(trimmed); seg != trimmed && reRtkCommandPrefix.MatchString(seg) {
			return seg
		}
	}
	return ""
}

// DetectCommandType scores all command/content detectors and returns the best match.
func DetectCommandType(text, explicitCommand string) CommandDetection {
	rawCmd := strings.TrimSpace(explicitCommand)
	if rawCmd == "" {
		rawCmd = DetectCommandFromText(text)
	}
	detectedCmd := SplitCompositeCommand(rawCmd)

	var best *CommandDetection
	for _, det := range rtkDetectors {
		var matchedPatterns []string
		cmdMatched := false
		if detectedCmd != "" {
			for _, re := range det.commandPatterns {
				if re.MatchString(detectedCmd) {
					cmdMatched = true
					matchedPatterns = append(matchedPatterns, re.String())
					break
				}
			}
		}

		contentMatches := 0
		for _, re := range det.contentPatterns {
			if re.MatchString(text) {
				contentMatches++
				matchedPatterns = append(matchedPatterns, re.String())
			}
		}

		if !cmdMatched && contentMatches == 0 {
			continue
		}

		score := float64(contentMatches) * 0.25
		if cmdMatched {
			score += 0.55
		}
		if score > 1.0 {
			score = 1.0
		}

		if best == nil || score > best.Confidence {
			best = &CommandDetection{
				Type:            det.typeName,
				Command:         detectedCmd,
				Confidence:      score,
				Category:        det.category,
				MatchedPatterns: matchedPatterns,
			}
		}
	}

	if best != nil {
		return *best
	}

	conf := 0.1
	if detectedCmd != "" {
		conf = 0.35
	}
	return CommandDetection{
		Type:       "unknown",
		Command:    detectedCmd,
		Confidence: conf,
		Category:   "generic",
	}
}

// IsDocumentLikeRead returns true when content resembles a source file or prose document
// rather than command output or an error trace.
func IsDocumentLikeRead(text string, det CommandDetection) bool {
	return det.Type == "unknown" && det.Command == "" && !hasStackTraceOrError(text)
}

func hasStackTraceOrError(text string) bool {
	for _, re := range reRtkStackOrErrorPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

func firstNLines(text string, limit int) []string {
	if text == "" || limit <= 0 {
		return nil
	}
	out := make([]string, 0, limit)
	start := 0
	for len(out) < limit && start <= len(text) {
		rel := strings.IndexByte(text[start:], '\n')
		if rel == -1 {
			out = append(out, strings.TrimSuffix(text[start:], "\r"))
			break
		}
		line := text[start : start+rel]
		out = append(out, strings.TrimSuffix(line, "\r"))
		start += rel + 1
	}
	return out
}
