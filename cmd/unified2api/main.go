package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"unified2api/internal/buildinfo"
	"unified2api/internal/compression"
	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/providers/chatgpt"
	"unified2api/internal/providers/claude"
	"unified2api/internal/providers/cloudflare"
	"unified2api/internal/providers/cmdcode"
	"unified2api/internal/providers/codebuddy"
	"unified2api/internal/providers/gemini"
	"unified2api/internal/providers/nvidianim"
	"unified2api/internal/providers/opencode"
	"unified2api/internal/providers/openrouter"
	"unified2api/internal/proxyintel"
	"unified2api/internal/security"
	"unified2api/internal/webtools"
)

type importPairSlice []string

func (s *importPairSlice) String() string { return strings.Join(*s, ",") }

func (s *importPairSlice) Set(val string) error {
	*s = append(*s, val)
	return nil
}

type redactingWriter struct {
	mu       sync.Mutex
	redactor *security.Redactor
	out      io.Writer
}

func (w *redactingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	scrubbed := w.redactor.Scrub(string(p))
	_, err := io.WriteString(w.out, scrubbed)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

type runningServer struct {
	name string
	srv  *http.Server
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "[unified2api] %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("unified2api", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var (
		configPath     string
		gatewayListen  string
		webListen      string
		mirrorListen   string
		releaseChannel string
		releaseRepo    string
		importOpenCode string
		importClaude   string
		importCmdCode  string
		importBackup   string
		importPairs    importPairSlice
		importForce    bool
		importOnly     bool
		showVersion    bool
		checkUpdate    bool
		applyUpdate    bool
	)

	fs.StringVar(&configPath, "config", "./config.json", "Path to unified2api config.json")
	fs.StringVar(&gatewayListen, "gateway-listen", "", "Override hub.gateway_listen")
	fs.StringVar(&webListen, "web-listen", "", "Override hub.webui_listen")
	fs.StringVar(&mirrorListen, "mirror-listen", "", "Override claude mirror listen address")
	fs.StringVar(&releaseChannel, "release-channel", "", "Override update channel (auto|dev|production; env UNIFIED2API_CHANNEL)")
	fs.StringVar(&releaseRepo, "release-repo", "", "Override GitHub release repository owner/repo (env UNIFIED2API_RELEASE_REPO)")
	fs.StringVar(&importOpenCode, "import-opencode", "", "Import opencode2api directory")
	fs.StringVar(&importClaude, "import-claude", "", "Import claude2api directory")
	fs.StringVar(&importCmdCode, "import-cmdcode", "", "Import cmdcode2api directory")
	fs.StringVar(&importBackup, "import-backup", "", "Restore unified2api data backup archive (.zip)")
	fs.Var(&importPairs, "import", "Repeatable provider=path import specification")
	fs.BoolVar(&importForce, "import-force", false, "Overwrite existing config/database targets during import")
	fs.BoolVar(&importOnly, "import-only", false, "Run import and exit without starting servers")
	fs.BoolVar(&showVersion, "version", false, "Print version and exit")
	fs.BoolVar(&checkUpdate, "check-update", false, "Check latest GitHub release and exit")
	fs.BoolVar(&applyUpdate, "update", false, "Download, verify SHA-256, and apply latest GitHub release, then exit")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if showVersion {
		fmt.Printf("unified2api %s\n", buildinfo.Version)
		return nil
	}

	if checkUpdate && applyUpdate {
		return errors.New("-check-update and -update cannot be combined")
	}

	absConfigPath, err := filepath.Abs(strings.TrimSpace(configPath))
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}

	redactor := security.NewRedactor()
	logger := slog.New(slog.NewTextHandler(&redactingWriter{
		redactor: redactor,
		out:      os.Stderr,
	}, &slog.HandlerOptions{Level: slog.LevelInfo}))

	sources, err := collectImportSources(importOpenCode, importClaude, importCmdCode, importPairs)
	if err != nil {
		return err
	}
	if checkUpdate || applyUpdate {
		if len(sources) > 0 || strings.TrimSpace(importBackup) != "" || importOnly || importForce {
			return errors.New("-check-update and -update cannot be combined with import options")
		}
		if (checkUpdate && fs.NArg() != 0) || fs.NArg() > 1 {
			return errors.New("usage: -check-update or -update [version]")
		}
		return runCLIUpdateCommand(context.Background(), absConfigPath, releaseChannel, releaseRepo, checkUpdate, fs.Arg(0))
	}
	if strings.TrimSpace(importBackup) != "" && len(sources) > 0 {
		return errors.New("-import-backup cannot be combined with legacy provider -import flags")
	}

	var store *hub.ConfigStore
	if strings.TrimSpace(importBackup) != "" {
		res, err := hub.ApplyDataBackupZipNow(context.Background(), importBackup, absConfigPath, "", importForce, logger)
		if err != nil {
			return fmt.Errorf("backup import failed: %w", err)
		}
		fmt.Printf("[import-backup] Config=%s Files=%d\n", absConfigPath, res.FilesCount)
		if importOnly {
			return nil
		}
	} else if len(sources) > 0 {
		importer := hub.NewImporter(map[hub.ProviderID]hub.ProviderImporterFunc{
			"opencode": opencode.ImportOpenCode,
			"claude":   claude.ImportClaude,
			"cmdcode":  cmdcode.ImportCmdCode,
		}, redactor)
		res, err := importer.Import(context.Background(), hub.ImportOptions{
			TargetConfigPath: absConfigPath,
			TargetDataDir:    filepath.Dir(absConfigPath),
			GatewayListen:    strings.TrimSpace(gatewayListen),
			WebUIListen:      strings.TrimSpace(webListen),
			Force:            importForce,
			Sources:          sources,
		})
		if err != nil {
			return fmt.Errorf("import failed: %w", err)
		}
		store = res.Store
		fmt.Printf("[import] Config=%s DataDir=%s Providers=%d APIKeys=%d Files=%d\n",
			res.ConfigPath, res.DataDir, len(res.Config.Providers), len(res.Config.Hub.APIKeys), len(res.CopiedFiles))
		for _, warn := range res.Warnings {
			fmt.Printf("[import] Warning=%s\n", redactor.Scrub(warn))
		}
		if importOnly {
			return nil
		}
	} else if importOnly {
		return errors.New("-import-only requires -import-backup or at least one -import-opencode, -import-claude, -import-cmdcode, or -import source")
	}

	if store == nil {
		if _, err := hub.ApplyPendingDataImport(context.Background(), absConfigPath, logger); err != nil {
			return fmt.Errorf("apply staged data import: %w", err)
		}
		if _, statErr := os.Stat(absConfigPath); statErr != nil {
			return fmt.Errorf("load config %q: %w", absConfigPath, statErr)
		}
		store, err = hub.NewConfigStore(absConfigPath, redactor)
		if err != nil {
			return fmt.Errorf("load config %q: %w", absConfigPath, err)
		}
	}

	if err := os.MkdirAll(store.DataDir(), 0o755); err != nil {
		return fmt.Errorf("create data directory %q: %w", store.DataDir(), err)
	}
	exePath := hub.ResolveCurrentExecutablePath()
	if exePath != "" {
		hub.CleanupStaleUpdateArtifacts(exePath, filepath.Join(store.DataDir(), "updates"))
	}

	snap := store.Snapshot()
	channelRes, effectiveReleaseRepo, err := resolveAppUpdates(context.Background(), releaseChannel, releaseRepo, snap.Hub.Updates)
	if err != nil {
		return err
	}

	sharedHub, err := buildSharedHubFromConfig(store.Snapshot().Hub.SharedPool)
	if err != nil {
		return fmt.Errorf("initialize shared proxy/resilience hub: %w", err)
	}
	defer sharedHub.Close()

	intelStore := proxyintel.NewStore(proxyintel.Options{
		CachePath: filepath.Join(store.DataDir(), "proxy-intel-cache.json"),
		Scrub:     redactor.Scrub,
	})
	sharedHub.SetIntelStore(intelStore)

	registry, poolBackend, err := registerAllProviders(store, sharedHub, intelStore, logger)
	if err != nil {
		return err
	}

	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = registry.ShutdownAll(shutdownCtx)
	}()

	secrets := append(registry.AllSecrets(), sharedHub.Secrets()...)
	store.RefreshRedactor(secrets...)

	if channelRes.Source == hub.ChannelSourceOwnerGitHub {
		logger.Info("[Updates] owner workstation detected, channel=dev", "source", channelRes.Source, "owner", channelRes.Owner, "repo", effectiveReleaseRepo)
	} else {
		logger.Info("[Updates] resolved release channel", "channel", channelRes.Channel, "repo", effectiveReleaseRepo, "source", channelRes.Source)
	}

	restartCh := make(chan struct{})
	var restartOnce sync.Once
	triggerRestart := func() {
		go func() {
			time.Sleep(400 * time.Millisecond)
			restartOnce.Do(func() {
				close(restartCh)
			})
		}()
	}

	keys := hub.NewKeyStore(store)
	auth := hub.NewAuthManager(store, logger)
	updates := hub.NewUpdateService(registry, channelRes.Channel, hub.ReleaseUpdateOptions{
		Repo:           effectiveReleaseRepo,
		CurrentVersion: buildinfo.Version,
	})
	var onRestart func()
	if isSupervisedProcess(os.Getenv) {
		onRestart = triggerRestart
	}
	var releaseApplier *hub.ReleaseApplier
	if rc, ok := updates.(*hub.ReleaseUpdateChecker); ok && channelRes.Channel == hub.ChannelProduction {
		releaseApplier = hub.NewReleaseApplier(hub.ReleaseApplierOptions{
			Checker:        rc,
			DataDir:        store.DataDir(),
			ExecutablePath: hub.ResolveCurrentExecutablePath(),
			OnRestart:      onRestart,
		})
	}
	mirrorBroker := hub.NewMirrorBroker(auth.VerifyAdminPassword)
	searchSvc := hub.NewSearchService(store, registry)
	fetcher := &webtools.Fetcher{}
	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, logger)
	if err != nil {
		return fmt.Errorf("initialize compression service: %w", err)
	}
	defer func() {
		if closeErr := compSvc.Close(); closeErr != nil {
			logger.Warn("compression service did not close cleanly", "error", closeErr)
		}
	}()
	if p, ok := registry.Get("codebuddy"); ok {
		if cb, ok := p.(*codebuddy.Provider); ok {
			cb.SetWebTools(searchSvc, fetcher)
		}
	}
	gatewayHandler := hub.NewGatewayRouterWithExtras(store, registry, keys, logger, hub.GatewayExtras{
		Search:      searchSvc,
		Fetch:       fetcher,
		Compression: compSvc,
	})

	effectiveGateway := strings.TrimSpace(gatewayListen)
	if effectiveGateway == "" {
		effectiveGateway = snap.Hub.GatewayListen
	}
	effectiveWebUI := strings.TrimSpace(webListen)
	if effectiveWebUI == "" {
		effectiveWebUI = snap.Hub.WebUIListen
	}
	effectiveWebUIEnabled := snap.Hub.WebUIEnabled

	tunnelSvc := hub.NewTunnelService(store, keys, effectiveGateway, redactor, logger)
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer stopCancel()
		if _, stopErr := tunnelSvc.Stop(stopCtx); stopErr != nil {
			logger.Warn("gateway tunnel did not stop cleanly", "error", stopErr)
		}
	}()

	type mirrorPlan struct {
		provider hub.MirrorProvider
		addr     string
		legacy   bool
		listener net.Listener
	}

	var (
		gatewayLn net.Listener
		webLn     net.Listener
		mirrors   []mirrorPlan
		bound     []net.Listener
	)
	closeAllListeners := func() {
		for _, ln := range bound {
			_ = ln.Close()
		}
	}

	gatewayLn, err = net.Listen("tcp", effectiveGateway)
	if err != nil {
		return fmt.Errorf("listen gateway %q: %w", effectiveGateway, err)
	}
	bound = append(bound, gatewayLn)

	if effectiveWebUIEnabled {
		webLn, err = net.Listen("tcp", effectiveWebUI)
		if err != nil {
			closeAllListeners()
			return fmt.Errorf("listen webui %q: %w", effectiveWebUI, err)
		}
		bound = append(bound, webLn)
	}

	effectiveMirrors := make(map[string]string)
	for _, mp := range registry.Mirrors() {
		entry, ok := store.ProviderEntry(mp.ID())
		if !ok || entry.Mirror == nil || !entry.Mirror.Enabled {
			continue
		}
		addr := strings.TrimSpace(mirrorListen)
		if addr == "" || mp.ID() != "claude" {
			addr = mp.MirrorListenAddr()
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			closeAllListeners()
			return fmt.Errorf("listen %s mirror %q: %w", mp.ID(), addr, err)
		}
		bound = append(bound, ln)
		effectiveMirrors[string(mp.ID())] = addr
		mirrors = append(mirrors, mirrorPlan{
			provider: mp,
			addr:     addr,
			legacy:   entry.Mirror.LegacyAPIEnabled,
			listener: ln,
		})
	}

	adminSrv, err := hub.NewAdminServer(hub.AdminServerOptions{
		Store:          store,
		Registry:       registry,
		Auth:           auth,
		Keys:           keys,
		Channel:        channelRes.Channel,
		Updates:        updates,
		ReleaseApplier: releaseApplier,
		Mirror:         mirrorBroker,
		Tunnel:         tunnelSvc,
		Gateway:        gatewayHandler,
		Pool:           poolBackend,
		Compression:    compSvc,
		Logger:         logger,
		Effective: hub.EffectiveListeners{
			GatewayListen: effectiveGateway,
			WebUIListen:   effectiveWebUI,
			WebUIEnabled:  effectiveWebUIEnabled,
			Mirrors:       effectiveMirrors,
		},
		StartedAt: time.Now(),
		OnRestart: onRestart,
	})
	if err != nil {
		closeAllListeners()
		return fmt.Errorf("initialize admin server: %w", err)
	}

	errCh := make(chan error, 2+len(mirrors))
	var servers []runningServer
	addServer := func(name string, ln net.Listener, h http.Handler) {
		srv := &http.Server{
			Handler:           h,
			ReadHeaderTimeout: 15 * time.Second,
			WriteTimeout:      0,
			IdleTimeout:       120 * time.Second,
		}
		servers = append(servers, runningServer{name: name, srv: srv})
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("http server stopped", "listener", name, "error", err)
				select {
				case errCh <- fmt.Errorf("%s: %w", name, err):
				default:
				}
			}
		}()
	}

	addServer("gateway("+effectiveGateway+")", gatewayLn, gatewayHandler)
	logger.Info("unified2api gateway listening", "addr", effectiveGateway, "version", buildinfo.Version)

	if webLn != nil {
		addServer("webui("+effectiveWebUI+")", webLn, adminSrv.Handler())
		logger.Info("unified2api webui listening", "addr", effectiveWebUI)
	}

	webOrigins := func() []string {
		return hub.WebUIAllowedOrigins(effectiveWebUI)
	}
	for _, plan := range mirrors {
		providerID := plan.provider.ID()
		mirrorHandler, err := plan.provider.MirrorHandler(hub.MirrorOptions{
			ValidateCredential: mirrorBroker.ValidateCredential,
			ResolveAPIKey: func(cred string) (hub.APIKeyRecord, bool) {
				rec, ok := keys.AuthenticateToken(cred)
				if !ok || !keys.HasScope(rec, providerID) {
					return hub.APIKeyRecord{}, false
				}
				return rec, true
			},
			ConsumeTicket:    mirrorBroker.ConsumeTicket,
			WebUIOrigins:     webOrigins,
			LegacyAPIEnabled: plan.legacy,
			APIHandler:       plan.provider.GatewayHandler(),
		})
		if err != nil {
			shutdownHTTPServers(servers)
			closeAllListeners()
			return fmt.Errorf("initialize %s mirror: %w", plan.provider.ID(), err)
		}
		addServer("mirror("+string(plan.provider.ID())+")", plan.listener, mirrorHandler)
		logger.Info("unified2api mirror listening", "provider", plan.provider.ID(), "addr", plan.addr)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var serveErr error
	select {
	case <-sigCtx.Done():
		logger.Info("shutting down unified2api")
	case <-restartCh:
		logger.Info("[Hub] shutting down unified2api for process restart")
	case serveErr = <-errCh:
		logger.Error("shutting down unified2api after listener failure", "error", serveErr)
	}
	shutdownHTTPServers(servers)
	return serveErr
}

type cliUpdateConfig struct {
	CurrentVersion          string
	Repo                    string
	APIBaseURL              string
	DataDir                 string
	ExecutablePath          string
	GOOS                    string
	GOARCH                  string
	AllowInsecureURLForTest bool
}

func runCLIUpdateCommand(ctx context.Context, configPath, flagChannel, flagRepo string, check bool, requestedVersion string) error {
	cfg, channel, err := resolveCLIUpdateConfig(ctx, configPath, flagChannel, flagRepo)
	if err != nil {
		return err
	}
	if channel != hub.ChannelProduction {
		return fmt.Errorf("GitHub release commands require the production channel (resolved %s); use -release-channel production to opt in", channel)
	}
	if check {
		snap, err := runCLIUpdateCheck(ctx, cfg)
		if err != nil {
			return err
		}
		if len(snap.Items) == 0 {
			fmt.Printf("Current=%s Channel=%s Latest=none UpdateAvailable=false\n", cfg.CurrentVersion, channel)
			return nil
		}
		item := snap.Items[0]
		fmt.Printf("Current=%s Channel=%s Latest=%s UpdateAvailable=%t ReleaseURL=%s\n",
			cfg.CurrentVersion, channel, item.LatestVersion, item.UpdateAvailable, item.ReleaseURL)
		return nil
	}
	cfg.ExecutablePath = hub.ResolveCurrentExecutablePath()
	res, err := runCLIUpdateApply(ctx, cfg, strings.TrimSpace(requestedVersion))
	if err != nil {
		return err
	}
	fmt.Printf("Channel=%s Applied=%t Version=%s Manual=%t Reason=%s\n", channel, res.Applied, res.Version, res.Manual, res.Reason)
	return nil
}

func resolveCLIUpdateConfig(ctx context.Context, configPath, flagChannel, flagRepo string) (cliUpdateConfig, hub.ReleaseChannel, error) {
	root, err := hub.ReadConfig(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return cliUpdateConfig{}, "", fmt.Errorf("load config %q: %w", configPath, err)
	}
	channel, repo, err := resolveAppUpdates(ctx, flagChannel, flagRepo, root.Hub.Updates)
	if err != nil {
		return cliUpdateConfig{}, "", err
	}
	dataDir := root.Hub.DataDir
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(filepath.Dir(configPath), dataDir)
	}
	return cliUpdateConfig{CurrentVersion: buildinfo.Version, Repo: repo, DataDir: filepath.Clean(dataDir)}, channel.Channel, nil
}

func resolveAppUpdates(ctx context.Context, flagChannel, flagRepo string, cfg *hub.UpdatesConfig) (hub.ChannelResolution, string, error) {
	explicit, repo, err := resolveEffectiveUpdatesInputs(flagChannel, flagRepo, cfg)
	if err != nil {
		return hub.ChannelResolution{}, "", fmt.Errorf("resolve update settings: %w", err)
	}
	opts := hub.ChannelResolveOptions{Explicit: explicit, BuildChannel: buildinfo.Channel, ReleaseRepo: repo}
	if cfg != nil {
		opts.ConfigChannel = cfg.Channel
	}
	channel, err := hub.ResolveReleaseChannelWithOptions(ctx, opts)
	if err != nil {
		return hub.ChannelResolution{}, "", fmt.Errorf("resolve release channel: %w", err)
	}
	return channel, repo, nil
}

func runCLIUpdateCheck(ctx context.Context, cfg cliUpdateConfig) (hub.UpstreamUpdatesSnapshot, error) {
	checker := hub.NewReleaseUpdateChecker(hub.ReleaseUpdateOptions{
		Repo:           cfg.Repo,
		CurrentVersion: cfg.CurrentVersion,
		APIBaseURL:     cfg.APIBaseURL,
	})
	return checker.FetchLatestFresh(ctx)
}

func runCLIUpdateApply(ctx context.Context, cfg cliUpdateConfig, requestedVersion string) (hub.ApplyResult, error) {
	checker := hub.NewReleaseUpdateChecker(hub.ReleaseUpdateOptions{
		Repo:           cfg.Repo,
		CurrentVersion: cfg.CurrentVersion,
		APIBaseURL:     cfg.APIBaseURL,
	})
	applier := hub.NewReleaseApplier(hub.ReleaseApplierOptions{
		Checker:                 checker,
		DataDir:                 cfg.DataDir,
		ExecutablePath:          cfg.ExecutablePath,
		GOOS:                    cfg.GOOS,
		GOARCH:                  cfg.GOARCH,
		AllowInsecureURLForTest: cfg.AllowInsecureURLForTest,
	})
	return applier.Apply(ctx, requestedVersion)
}

func resolveEffectiveUpdatesInputs(flagChannel, flagRepo string, cfg *hub.UpdatesConfig) (explicitChannel, releaseRepo string, err error) {
	explicitChannel = strings.TrimSpace(flagChannel)
	if explicitChannel == "" {
		explicitChannel = strings.TrimSpace(os.Getenv("UNIFIED2API_CHANNEL"))
	}
	rawRepo := strings.TrimSpace(flagRepo)
	if rawRepo == "" {
		rawRepo = strings.TrimSpace(os.Getenv("UNIFIED2API_RELEASE_REPO"))
	}
	if rawRepo == "" && cfg != nil {
		rawRepo = strings.TrimSpace(cfg.ReleaseRepo)
	}
	releaseRepo, err = hub.NormalizeReleaseRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	return explicitChannel, releaseRepo, nil
}

// isSupervisedProcess reports whether unified2api is running under a process supervisor
// (such as PM2 or systemd) that will automatically restart the binary after graceful exit.
// Set UNIFIED2API_SUPERVISED=1|true|yes to force auto-restart or 0|false|no to disable it.
func isSupervisedProcess(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := strings.ToLower(strings.TrimSpace(getenv("UNIFIED2API_SUPERVISED"))); raw != "" {
		switch raw {
		case "1", "true", "yes":
			return true
		case "0", "false", "no":
			return false
		}
	}
	for _, key := range []string{"pm_id", "PM2_HOME", "PM2_USAGE", "INVOCATION_ID"} {
		if strings.TrimSpace(getenv(key)) != "" {
			return true
		}
	}
	return false
}

func collectImportSources(opencodeDir, claudeDir, cmdcodeDir string, extraPairs []string) ([]hub.ImportRequest, error) {
	var sources []hub.ImportRequest
	if v := normalizeImportDir(opencodeDir); v != "" {
		sources = append(sources, hub.ImportRequest{ProviderID: "opencode", SourceDir: v})
	}
	if v := normalizeImportDir(claudeDir); v != "" {
		sources = append(sources, hub.ImportRequest{ProviderID: "claude", SourceDir: v})
	}
	if v := normalizeImportDir(cmdcodeDir); v != "" {
		sources = append(sources, hub.ImportRequest{ProviderID: "cmdcode", SourceDir: v})
	}
	for _, pair := range extraPairs {
		rawID, rawPath, ok := strings.Cut(pair, "=")
		id := hub.ProviderID(strings.TrimSpace(rawID))
		dir := normalizeImportDir(rawPath)
		if !ok || id == "" || dir == "" {
			return nil, fmt.Errorf("invalid -import specification %q: expected id=path", pair)
		}
		sources = append(sources, hub.ImportRequest{ProviderID: id, SourceDir: dir})
	}
	return sources, nil
}

func normalizeImportDir(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if info, err := os.Stat(trimmed); err == nil && !info.IsDir() {
		return filepath.Dir(trimmed)
	}
	return trimmed
}

func shutdownHTTPServers(servers []runningServer) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, item := range servers {
		wg.Add(1)
		go func(s runningServer) {
			defer wg.Done()
			_ = s.srv.Shutdown(ctx)
		}(item)
	}
	wg.Wait()
}

func buildSharedHubFromConfig(cfg *hub.SharedPoolConfig) (*freekit.SharedHub, error) {
	if cfg == nil {
		return freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
	}
	return freekit.NewSharedHub(convertSharedProxies(cfg.Proxies), convertSharedResilience(cfg.Resilience))
}

func registerAllProviders(store *hub.ConfigStore, sharedHub *freekit.SharedHub, intelStore *proxyintel.Store, logger *slog.Logger) (*hub.Registry, hub.PoolAdminBackend, error) {
	registry := hub.NewRegistry()
	backend := &poolAdminAdapter{
		sh:  sharedHub,
		reg: registry,
	}

	refreshSecrets := func() {
		secrets := registry.AllSecrets()
		if sharedHub != nil {
			secrets = append(secrets, sharedHub.Secrets()...)
		}
		store.RefreshRedactor(secrets...)
	}

	opencodeProv, err := opencode.NewProvider(store)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize opencode provider: %w", err)
	}
	if intelStore != nil {
		opencodeProv.SetProxyIntelStore(intelStore)
	}
	if err := registry.Register(opencodeProv); err != nil {
		return nil, nil, err
	}

	claudeProv, err := claude.NewProvider(store)
	if err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, fmt.Errorf("initialize claude provider: %w", err)
	}
	if sharedHub != nil {
		claudeProv.SetProxyResolver(sharedHub.ResolveProxyURL)
	}
	if err := registry.Register(claudeProv); err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, err
	}

	cmdcodeProv, err := cmdcode.NewProvider(store, refreshSecrets)
	if err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, fmt.Errorf("initialize cmdcode provider: %w", err)
	}
	if err := registry.Register(cmdcodeProv); err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, err
	}

	// Gemini is a first-class provider (embedded gemini-web2api-go), not a free-tier
	// mirror entry: it owns a cookie pool, a proxy pool and its own SQLite store.
	geminiProv, err := gemini.NewProvider(store, refreshSecrets)
	if err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, fmt.Errorf("initialize gemini provider: %w", err)
	}
	if intelStore != nil {
		geminiProv.SetProxyIntelStore(intelStore)
	}
	if err := registry.Register(geminiProv); err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, err
	}

	// CodeBuddy is a first-class native provider supporting International and China endpoints.
	codebuddyProv, err := codebuddy.NewProvider(store, refreshSecrets)
	if err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, fmt.Errorf("initialize codebuddy provider: %w", err)
	}
	codebuddyProv.SetLogger(logger)
	if err := registry.Register(codebuddyProv); err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, err
	}

	// ChatGPT is a first-class embedded text-only provider with its own SQLite account store.
	chatgptProv, err := chatgpt.NewProvider(store, refreshSecrets)
	if err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, fmt.Errorf("initialize chatgpt provider: %w", err)
	}
	if err := registry.Register(chatgptProv); err != nil {
		_ = registry.ShutdownAll(context.Background())
		return nil, nil, err
	}

	freeBuilders := []struct {
		id    string
		build func() (hub.Provider, error)
	}{
		{
			id: freekit.ProviderOpenRouter,
			build: func() (hub.Provider, error) {
				return openrouter.NewProvider(store, sharedHub, refreshSecrets)
			},
		},
		{
			id: freekit.ProviderCloudflare,
			build: func() (hub.Provider, error) {
				return cloudflare.NewProvider(store, sharedHub, refreshSecrets)
			},
		},
		{
			id: freekit.ProviderNvidiaNIM,
			build: func() (hub.Provider, error) {
				return nvidianim.NewProvider(store, sharedHub, refreshSecrets)
			},
		},
	}

	for _, entry := range freeBuilders {
		prov, pErr := entry.build()
		if pErr != nil {
			_ = registry.ShutdownAll(context.Background())
			return nil, nil, fmt.Errorf("initialize %s provider: %w", entry.id, pErr)
		}
		if rErr := registry.Register(prov); rErr != nil {
			_ = registry.ShutdownAll(context.Background())
			return nil, nil, rErr
		}
	}

	refreshSecrets()
	if logger != nil {
		logger.Info("registered providers", "count", len(registry.All()))
	}
	return registry, backend, nil
}

func convertSharedProxies(src []hub.SharedProxyConfig) []freekit.ProxyProfile {
	if len(src) == 0 {
		return nil
	}
	out := make([]freekit.ProxyProfile, 0, len(src))
	for _, p := range src {
		out = append(out, freekit.ProxyProfile{
			ID:        p.ID,
			Name:      p.Name,
			URL:       p.URL,
			Enabled:   p.Enabled,
			Paused:    p.Paused,
			Trashed:   p.Trashed,
			TrashedAt: p.TrashedAt,
		})
	}
	return out
}

func cloneBoolPtr(src *bool) *bool {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

func convertSharedResilience(src *hub.SharedResilienceConfig) freekit.ResilienceConfig {
	res := freekit.DefaultResilienceConfig()
	if src == nil {
		return res
	}
	if src.BaseCooldownSec > 0 {
		res.BaseCooldownSec = src.BaseCooldownSec
	}
	if src.MaxBackoffSteps > 0 {
		res.MaxBackoffSteps = src.MaxBackoffSteps
	}
	if src.RetryAfterMaxSec > 0 {
		res.RetryAfterMaxSec = src.RetryAfterMaxSec
	}
	if src.AuthFailureThreshold > 0 {
		res.AuthFailureThreshold = src.AuthFailureThreshold
	}
	if src.CBFailureThreshold > 0 {
		res.CBFailureThreshold = src.CBFailureThreshold
	}
	if src.CBResetSec > 0 {
		res.CBResetSec = src.CBResetSec
	}
	if src.RecoveryProbeSec > 0 {
		res.RecoveryProbeSec = src.RecoveryProbeSec
	}
	if src.AutoPauseProxy != nil {
		res.AutoPauseProxy = cloneBoolPtr(src.AutoPauseProxy)
	}
	if src.SingleFlightRecovery != nil {
		res.SingleFlightRecovery = cloneBoolPtr(src.SingleFlightRecovery)
	}
	return res
}

type poolAdminAdapter struct {
	sh  *freekit.SharedHub
	reg *hub.Registry
}

type freekitRuntimeProvider interface {
	Runtime() *freekit.Runtime
}

func normalizePoolProxyURL(rawURL string) string {
	clean := strings.TrimSpace(rawURL)
	if len(clean) >= 5 && strings.EqualFold(clean[:5], "pool+") {
		clean = strings.TrimSpace(clean[5:])
	}
	if len(clean) >= 5 && strings.EqualFold(clean[len(clean)-5:], "#pool") {
		clean = strings.TrimSpace(clean[:len(clean)-5])
	}
	lower := strings.ToLower(clean)
	if strings.HasPrefix(lower, "socks://") {
		clean = "socks5h://" + clean[len("socks://"):]
	} else if strings.HasPrefix(lower, "socks5://") {
		clean = "socks5h://" + clean[len("socks5://"):]
	}
	return clean
}

func (a *poolAdminAdapter) proxyURLToIDMap() map[string]string {
	out := make(map[string]string)
	if a.sh == nil {
		return out
	}
	for _, p := range a.sh.RawProxyProfiles() {
		clean := normalizePoolProxyURL(p.URL)
		if clean == "" {
			continue
		}
		if _, exists := out[clean]; !exists {
			out[clean] = p.ID
		}
	}
	return out
}

func (a *poolAdminAdapter) assignedCountsByProxy() map[string]map[string]int {
	byProxy := make(map[string]map[string]int)
	if a.reg == nil {
		return byProxy
	}
	add := func(proxyID, providerID string, delta int) {
		proxyID = strings.TrimSpace(proxyID)
		if proxyID == "" || delta <= 0 {
			return
		}
		if byProxy[proxyID] == nil {
			byProxy[proxyID] = make(map[string]int)
		}
		byProxy[proxyID][providerID] += delta
	}

	urlToProxyID := a.proxyURLToIDMap()
	for _, p := range a.reg.All() {
		pid := string(p.ID())
		if fk, ok := p.(freekitRuntimeProvider); ok && fk.Runtime() != nil {
			for proxyID, count := range fk.Runtime().KeyProxyCounts() {
				add(proxyID, pid, count)
			}
			continue
		}
		if cp, ok := p.(*claude.Provider); ok {
			for proxyID, count := range cp.AccountProxyCounts() {
				add(proxyID, pid, count)
			}
			continue
		}
		if gp, ok := p.(*gemini.Provider); ok {
			for rawURL, count := range gp.AccountProxyCountsByURL() {
				if proxyID := urlToProxyID[normalizePoolProxyURL(rawURL)]; proxyID != "" {
					add(proxyID, pid, count)
				}
			}
			continue
		}
		if cg, ok := p.(*chatgpt.Provider); ok {
			for rawURL, count := range cg.AccountProxyCountsByURL() {
				if proxyID := urlToProxyID[normalizePoolProxyURL(rawURL)]; proxyID != "" {
					add(proxyID, pid, count)
				}
			}
			continue
		}
		if cb, ok := p.(*codebuddy.Provider); ok {
			for rawURL, count := range cb.AccountProxyCountsByURL() {
				if proxyID := urlToProxyID[normalizePoolProxyURL(rawURL)]; proxyID != "" {
					add(proxyID, pid, count)
				}
			}
		}
	}
	return byProxy
}

func (a *poolAdminAdapter) enrichProxySnapshots(views []hub.PoolProxyView) []hub.PoolProxyView {
	counts := a.assignedCountsByProxy()
	for i := range views {
		perProvider := counts[views[i].ID]
		if len(perProvider) == 0 {
			views[i].AssignedCount = 0
			views[i].AssignedByProvider = nil
			continue
		}
		copied := make(map[string]int, len(perProvider))
		total := 0
		for prov, n := range perProvider {
			copied[prov] = n
			total += n
		}
		views[i].AssignedCount = total
		views[i].AssignedByProvider = copied
	}
	return views
}

func (a *poolAdminAdapter) ProxySnapshots() []hub.PoolProxyView {
	if a.sh == nil {
		return []hub.PoolProxyView{}
	}
	return a.enrichProxySnapshots(convertProxySnapshots(a.sh.ProxySnapshots()))
}

func (a *poolAdminAdapter) UpdateProxies(proxies []hub.SharedProxyConfig) error {
	if a.sh == nil {
		return nil
	}
	return a.sh.UpdateProxies(convertSharedProxies(proxies))
}

func (a *poolAdminAdapter) ProbeProxies(ctx context.Context, ids []string) ([]hub.PoolProxyView, error) {
	if a.sh == nil {
		return []hub.PoolProxyView{}, nil
	}
	snaps := a.sh.ProbeProxyIDs(ctx, ids, 12)
	return a.enrichProxySnapshots(convertProxySnapshots(snaps)), nil
}

func (a *poolAdminAdapter) AssignProxies(_ context.Context, req hub.ProxyAssignRequest) (hub.ProxyAssignResponse, error) {
	if a.sh == nil || a.reg == nil {
		return hub.ProxyAssignResponse{}, errors.New("shared pool backend is not initialized")
	}

	allSnapshots := a.ProxySnapshots()
	snapByID := make(map[string]hub.PoolProxyView, len(allSnapshots))
	for _, s := range allSnapshots {
		snapByID[s.ID] = s
	}

	rawProfileByID := make(map[string]freekit.ProxyProfile)
	urlToProxyID := make(map[string]string)
	for _, p := range a.sh.RawProxyProfiles() {
		rawProfileByID[p.ID] = p
		if clean := normalizePoolProxyURL(p.URL); clean != "" {
			if _, exists := urlToProxyID[clean]; !exists {
				urlToProxyID[clean] = p.ID
			}
		}
	}

	// Build candidate list in requested order when ProxyIDs is supplied, or all shared proxies otherwise.
	candidates := make([]hub.ProxyAssignCandidate, 0, len(allSnapshots))
	appendCandidate := func(s hub.PoolProxyView) {
		if s.Trashed {
			return
		}
		candidates = append(candidates, hub.ProxyAssignCandidate{
			ID:          s.ID,
			Name:        s.Name,
			Enabled:     s.Enabled,
			Paused:      s.Paused,
			Unhealthy:   s.ConsecutiveFailures >= 2,
			CurrentLoad: s.AssignedCount,
		})
	}
	if len(req.ProxyIDs) > 0 {
		seen := make(map[string]struct{}, len(req.ProxyIDs))
		for _, rawID := range req.ProxyIDs {
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			if s, ok := snapByID[id]; ok {
				appendCandidate(s)
			}
		}
		if req.Mode == hub.ProxyAssignModeSingle {
			if tid := strings.TrimSpace(req.TargetProxyID); tid != "" {
				if _, already := seen[tid]; !already {
					if s, ok := snapByID[tid]; ok {
						appendCandidate(s)
					}
				}
			}
		}
	} else {
		for _, s := range allSnapshots {
			appendCandidate(s)
		}
	}

	// Snapshot current proxy bindings per provider.
	freekitRuntimes := make(map[string]*freekit.Runtime)
	freekitProxyMaps := make(map[string]map[string]string)
	freekitNameMaps := make(map[string]map[string]string)
	var claudeProv *claude.Provider
	var claudeProxyMap map[string]string
	var geminiProv *gemini.Provider
	var geminiProxyURLs map[int64]string
	var geminiLabels map[int64]string
	var chatgptProv *chatgpt.Provider
	var chatgptProxyURLs map[string]string
	var chatgptLabels map[string]string
	var codebuddyProv *codebuddy.Provider
	var codebuddyProxyURLs map[string]string
	var codebuddyLabels map[string]string

	for _, p := range a.reg.All() {
		pid := string(p.ID())
		if fk, ok := p.(freekitRuntimeProvider); ok && fk.Runtime() != nil {
			freekitRuntimes[pid] = fk.Runtime()
			freekitProxyMaps[pid] = fk.Runtime().KeyProxyMap()
			freekitNameMaps[pid] = fk.Runtime().KeyNameMap()
			continue
		}
		if cp, ok := p.(*claude.Provider); ok {
			claudeProv = cp
			claudeProxyMap = cp.AccountProxyMap()
			continue
		}
		if gp, ok := p.(*gemini.Provider); ok {
			geminiProv = gp
			continue
		}
		if cg, ok := p.(*chatgpt.Provider); ok {
			chatgptProv = cg
			continue
		}
		if cb, ok := p.(*codebuddy.Provider); ok {
			codebuddyProv = cb
		}
	}

	// Lazily fetch Gemini, ChatGPT & CodeBuddy account maps only when referenced in targets.
	for _, ref := range req.Targets {
		switch strings.ToLower(strings.TrimSpace(ref.ProviderID)) {
		case "gemini":
			if geminiProv != nil && geminiProxyURLs == nil {
				geminiProxyURLs = geminiProv.AccountProxyURLMap()
				geminiLabels = geminiProv.AccountLabels()
			}
		case "chatgpt":
			if chatgptProv != nil && chatgptProxyURLs == nil {
				chatgptProxyURLs = chatgptProv.AccountProxyURLMap()
				chatgptLabels = chatgptProv.AccountLabels()
			}
		case "codebuddy":
			if codebuddyProv != nil && codebuddyProxyURLs == nil {
				codebuddyProxyURLs = codebuddyProv.AccountProxyURLMap()
				codebuddyLabels = codebuddyProv.AccountLabels()
			}
		}
	}

	resolvedTargets := make([]hub.ProxyAssignTarget, 0, len(req.Targets))
	for _, ref := range req.Targets {
		provID := strings.ToLower(strings.TrimSpace(ref.ProviderID))
		acctID := strings.TrimSpace(ref.AccountID)
		if provID == "" || acctID == "" {
			continue
		}
		var curProxyID, curProxyName, acctName string
		switch provID {
		case "claude":
			if claudeProv == nil {
				return hub.ProxyAssignResponse{}, fmt.Errorf("%w: claude provider is unavailable", hub.ErrInvalidProxyAssignRequest)
			}
			curProxyID = strings.TrimSpace(claudeProxyMap[acctID])
			acctName = acctID
		case "gemini":
			if geminiProv == nil {
				return hub.ProxyAssignResponse{}, fmt.Errorf("%w: gemini provider is unavailable", hub.ErrInvalidProxyAssignRequest)
			}
			numID, parseErr := strconv.ParseInt(acctID, 10, 64)
			if parseErr != nil || numID <= 0 {
				return hub.ProxyAssignResponse{}, fmt.Errorf("%w: invalid gemini account_id %q", hub.ErrInvalidProxyAssignRequest, acctID)
			}
			acctName = geminiLabels[numID]
			if acctName == "" {
				acctName = "#" + acctID
			}
			if rawURL := strings.TrimSpace(geminiProxyURLs[numID]); rawURL != "" {
				if mappedID := urlToProxyID[normalizePoolProxyURL(rawURL)]; mappedID != "" {
					curProxyID = mappedID
				} else {
					// Preserve protection under only_unassigned when bound to a Gemini-only proxy.
					curProxyID = "gemini-local"
					curProxyName = security.RedactURL(rawURL)
				}
			}
		case "chatgpt":
			if chatgptProv == nil {
				return hub.ProxyAssignResponse{}, fmt.Errorf("%w: chatgpt provider is unavailable", hub.ErrInvalidProxyAssignRequest)
			}
			acctName = chatgptLabels[acctID]
			if acctName == "" {
				acctName = acctID
			}
			if rawURL := strings.TrimSpace(chatgptProxyURLs[acctID]); rawURL != "" {
				if mappedID := urlToProxyID[normalizePoolProxyURL(rawURL)]; mappedID != "" {
					curProxyID = mappedID
				} else {
					curProxyID = "chatgpt-local"
					curProxyName = security.RedactURL(rawURL)
				}
			}
		case "codebuddy":
			if codebuddyProv == nil {
				return hub.ProxyAssignResponse{}, fmt.Errorf("%w: codebuddy provider is unavailable", hub.ErrInvalidProxyAssignRequest)
			}
			acctName = codebuddyLabels[acctID]
			if acctName == "" {
				acctName = acctID
			}
			if rawURL := strings.TrimSpace(codebuddyProxyURLs[acctID]); rawURL != "" {
				if mappedID := urlToProxyID[normalizePoolProxyURL(rawURL)]; mappedID != "" {
					curProxyID = mappedID
				} else {
					curProxyID = "codebuddy-local"
					curProxyName = security.RedactURL(rawURL)
				}
			}
		default:
			if _, ok := freekitRuntimes[provID]; !ok {
				return hub.ProxyAssignResponse{}, fmt.Errorf("%w: unsupported provider %q", hub.ErrInvalidProxyAssignRequest, provID)
			}
			curProxyID = strings.TrimSpace(freekitProxyMaps[provID][acctID])
			acctName = freekitNameMaps[provID][acctID]
			if acctName == "" {
				acctName = acctID
			}
		}
		if curProxyID != "" && curProxyName == "" {
			if s, ok := snapByID[curProxyID]; ok {
				curProxyName = s.Name
			}
		}
		resolvedTargets = append(resolvedTargets, hub.ProxyAssignTarget{
			ProviderID:       provID,
			AccountID:        acctID,
			AccountName:      acctName,
			CurrentProxyID:   curProxyID,
			CurrentProxyName: curProxyName,
		})
	}

	onlyUnassigned := true
	if req.OnlyUnassigned != nil {
		onlyUnassigned = *req.OnlyUnassigned
	}
	skipUnhealthy := true
	if req.SkipUnhealthy != nil {
		skipUnhealthy = *req.SkipUnhealthy
	}

	plan, err := hub.PlanProxyAssignments(resolvedTargets, candidates, hub.ProxyAssignOptions{
		Mode:           req.Mode,
		TargetProxyID:  req.TargetProxyID,
		OnlyUnassigned: onlyUnassigned,
		SkipUnhealthy:  skipUnhealthy,
	})
	if err != nil {
		return hub.ProxyAssignResponse{}, fmt.Errorf("%w: %v", hub.ErrInvalidProxyAssignRequest, err)
	}

	if req.DryRun {
		return hub.ProxyAssignResponse{
			DryRun:            true,
			Applied:           false,
			Mode:              plan.Mode,
			Items:             plan.Items,
			PlannedCount:      plan.PlannedCount,
			AppliedCount:      0,
			SkippedCount:      plan.SkippedCount,
			DeduplicatedCount: plan.DeduplicatedCount,
			ProxyLoadsAfter:   plan.ProxyLoadsAfter,
			Proxies:           allSnapshots,
		}, nil
	}

	// Group planned mutations by provider.
	freekitUpdates := make(map[string]map[string]string)
	claudeUpdates := make(map[string]string)
	geminiPending := make(map[int64]string)     // accountID -> sharedProxyID ("" for unassign)
	chatgptPending := make(map[string]string)   // accountID -> sharedProxyID ("" for unassign)
	codebuddyPending := make(map[string]string) // accountID -> sharedProxyID ("" for unassign)

	for _, item := range plan.Items {
		if item.Status != hub.ProxyAssignStatusPlanned {
			continue
		}
		switch item.ProviderID {
		case "claude":
			claudeUpdates[item.AccountID] = item.NewProxyID
		case "gemini":
			numID, err := strconv.ParseInt(item.AccountID, 10, 64)
			if err != nil || numID <= 0 {
				return hub.ProxyAssignResponse{}, fmt.Errorf("invalid gemini account id %q", item.AccountID)
			}
			geminiPending[numID] = item.NewProxyID
		case "chatgpt":
			chatgptPending[item.AccountID] = item.NewProxyID
		case "codebuddy":
			codebuddyPending[item.AccountID] = item.NewProxyID
		default:
			if freekitUpdates[item.ProviderID] == nil {
				freekitUpdates[item.ProviderID] = make(map[string]string)
			}
			freekitUpdates[item.ProviderID][item.AccountID] = item.NewProxyID
		}
	}

	// Apply FreeKit key batch updates.
	for provID, updates := range freekitUpdates {
		rt := freekitRuntimes[provID]
		if rt == nil {
			continue
		}
		if err := rt.UpdateKeysProxyBatch(updates); err != nil {
			return hub.ProxyAssignResponse{}, fmt.Errorf("apply %s proxy batch: %w", provID, err)
		}
	}

	// Apply Claude account batch updates.
	if len(claudeUpdates) > 0 && claudeProv != nil {
		if err := claudeProv.UpdateAccountsProxyBatch(claudeUpdates); err != nil {
			return hub.ProxyAssignResponse{}, fmt.Errorf("apply claude proxy batch: %w", err)
		}
	}

	// Bridge shared proxies into Gemini SQLite and apply Gemini batch updates atomically.
	if len(geminiPending) > 0 && geminiProv != nil {
		ensuredIDs := make(map[string]int64)
		geminiUpdates := make(map[int64]int64, len(geminiPending))
		for acctID, sharedProxyID := range geminiPending {
			if sharedProxyID == "" {
				geminiUpdates[acctID] = 0
				continue
			}
			gid, cached := ensuredIDs[sharedProxyID]
			if !cached {
				prof, ok := rawProfileByID[sharedProxyID]
				if !ok {
					return hub.ProxyAssignResponse{}, fmt.Errorf("shared proxy %q not found for gemini bridge", sharedProxyID)
				}
				var ensureErr error
				gid, ensureErr = geminiProv.EnsureProxyByURL(prof.Name, prof.URL, prof.Enabled)
				if ensureErr != nil {
					return hub.ProxyAssignResponse{}, fmt.Errorf("bridge proxy %q to gemini: %w", sharedProxyID, ensureErr)
				}
				ensuredIDs[sharedProxyID] = gid
			}
			geminiUpdates[acctID] = gid
		}
		if err := geminiProv.BindAccountsProxyBatch(geminiUpdates); err != nil {
			return hub.ProxyAssignResponse{}, fmt.Errorf("apply gemini proxy batch: %w", err)
		}
	}

	if len(chatgptPending) > 0 && chatgptProv != nil {
		chatgptUpdates := make(map[string]string, len(chatgptPending))
		for acctID, sharedProxyID := range chatgptPending {
			if sharedProxyID == "" {
				chatgptUpdates[acctID] = ""
				continue
			}
			prof, ok := rawProfileByID[sharedProxyID]
			if !ok {
				return hub.ProxyAssignResponse{}, fmt.Errorf("shared proxy %q not found for chatgpt bridge", sharedProxyID)
			}
			chatgptUpdates[acctID] = normalizePoolProxyURL(prof.URL)
		}
		if err := chatgptProv.BindAccountsProxyBatch(chatgptUpdates); err != nil {
			return hub.ProxyAssignResponse{}, fmt.Errorf("apply chatgpt proxy batch: %w", err)
		}
	}

	if len(codebuddyPending) > 0 && codebuddyProv != nil {
		codebuddyUpdates := make(map[string]string, len(codebuddyPending))
		for acctID, sharedProxyID := range codebuddyPending {
			if sharedProxyID == "" {
				codebuddyUpdates[acctID] = ""
				continue
			}
			prof, ok := rawProfileByID[sharedProxyID]
			if !ok {
				return hub.ProxyAssignResponse{}, fmt.Errorf("shared proxy %q not found for codebuddy bridge", sharedProxyID)
			}
			codebuddyUpdates[acctID] = normalizePoolProxyURL(prof.URL)
		}
		if err := codebuddyProv.BindAccountsProxyBatch(codebuddyUpdates); err != nil {
			return hub.ProxyAssignResponse{}, fmt.Errorf("apply codebuddy proxy batch: %w", err)
		}
	}

	return hub.ProxyAssignResponse{
		DryRun:            false,
		Applied:           true,
		Mode:              plan.Mode,
		Items:             plan.Items,
		PlannedCount:      plan.PlannedCount,
		AppliedCount:      plan.PlannedCount,
		SkippedCount:      plan.SkippedCount,
		DeduplicatedCount: plan.DeduplicatedCount,
		ProxyLoadsAfter:   plan.ProxyLoadsAfter,
		Proxies:           a.ProxySnapshots(),
	}, nil
}

func (a *poolAdminAdapter) Cooldowns() []hub.PoolCooldownView {
	if a.sh == nil {
		return []hub.PoolCooldownView{}
	}
	items := a.sh.AllCooldowns()
	out := make([]hub.PoolCooldownView, 0, len(items))
	for _, item := range items {
		provName := item.ProviderID
		if a.reg != nil {
			if p, ok := a.reg.Get(hub.ProviderID(item.ProviderID)); ok {
				provName = p.Name()
			}
		}
		out = append(out, hub.PoolCooldownView{
			ID:           item.ProviderID + ":" + item.KeyID + ":" + item.Scope + ":" + item.Model,
			ProviderID:   item.ProviderID,
			ProviderName: provName,
			QuotaGroup:   item.QuotaGroup,
			KeyID:        item.KeyID,
			Model:        item.Model,
			Scope:        item.Scope,
			Reason:       item.Reason,
			RemainingSec: item.RemainingSec,
			ResetsAt:     item.ResetsAt,
			DailyUsed:    item.DailyUsed,
			DailyLimit:   item.DailyLimit,
		})
	}
	return out
}

func (a *poolAdminAdapter) ClearCooldowns(providerID, keyID, quotaGroup, model string) int {
	if a.sh == nil {
		return 0
	}
	if quotaGroup == "" {
		return a.sh.ClearCooldowns(providerID, keyID, model)
	}
	cleared := 0
	seen := make(map[string]struct{})
	for _, item := range a.sh.AllCooldowns() {
		if providerID != "" && item.ProviderID != providerID {
			continue
		}
		if keyID != "" && item.KeyID != keyID {
			continue
		}
		if item.QuotaGroup != quotaGroup {
			continue
		}
		k := item.ProviderID + "\x00" + item.KeyID
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		cleared += a.sh.ClearCooldowns(item.ProviderID, item.KeyID, model)
	}
	return cleared
}

func (a *poolAdminAdapter) Resilience() hub.SharedResilienceConfig {
	res := freekit.DefaultResilienceConfig()
	if a.sh != nil {
		res = a.sh.Resilience()
	}
	autoPause := res.AutoPauseEnabled()
	singleFlight := res.SingleFlightEnabled()
	return hub.SharedResilienceConfig{
		BaseCooldownSec:      res.BaseCooldownSec,
		MaxBackoffSteps:      res.MaxBackoffSteps,
		RetryAfterMaxSec:     res.RetryAfterMaxSec,
		AuthFailureThreshold: res.AuthFailureThreshold,
		CBFailureThreshold:   res.CBFailureThreshold,
		CBResetSec:           res.CBResetSec,
		RecoveryProbeSec:     res.RecoveryProbeSec,
		AutoPauseProxy:       &autoPause,
		SingleFlightRecovery: &singleFlight,
	}
}

func (a *poolAdminAdapter) UpdateResilience(cfg hub.SharedResilienceConfig) error {
	if a.sh == nil {
		return nil
	}
	return a.sh.UpdateResilience(convertSharedResilience(&cfg))
}

func (a *poolAdminAdapter) SyncFromConfig(cfg *hub.SharedPoolConfig) error {
	if a.sh == nil {
		return nil
	}
	if cfg == nil {
		if err := a.sh.UpdateProxies(nil); err != nil {
			return err
		}
		return a.sh.UpdateResilience(freekit.DefaultResilienceConfig())
	}
	if err := a.sh.UpdateProxies(convertSharedProxies(cfg.Proxies)); err != nil {
		return err
	}
	return a.sh.UpdateResilience(convertSharedResilience(cfg.Resilience))
}

func (a *poolAdminAdapter) Secrets() []string {
	if a.sh == nil {
		return nil
	}
	return a.sh.Secrets()
}

func convertProxySnapshots(snaps []freekit.ProxySnapshot) []hub.PoolProxyView {
	out := make([]hub.PoolProxyView, 0, len(snaps))
	for _, s := range snaps {
		red := security.RedactURL(s.URL)
		checkedAt := ""
		if s.LastProbedAt != nil {
			checkedAt = s.LastProbedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, hub.PoolProxyView{
			ID:                  s.ID,
			Name:                s.Name,
			URL:                 red,
			MaskedURL:           red,
			Kind:                s.Kind,
			Type:                s.Kind,
			Enabled:             s.Enabled,
			Paused:              s.Paused,
			Trashed:             s.Trashed,
			TrashedAt:           s.TrashedAt,
			ConsecutiveFailures: s.ConsecutiveFailures,
			LatencyMS:           s.LatencyMS,
			ExitIP:              s.ExitIP,
			ExitIPv4:            s.ExitIPv4,
			ExitIPv6:            s.ExitIPv6,
			IPVersion:           s.IPVersion,
			CountryCode:         s.CountryCode,
			Country:             s.Country,
			Region:              s.Region,
			City:                s.City,
			Timezone:            s.Timezone,
			ISP:                 s.ISP,
			Org:                 s.Org,
			ASN:                 s.ASN,
			IPType:              s.IPType,
			CleanScore:          s.CleanScore,
			CleanLevel:          s.CleanLevel,
			RiskFlags:           s.RiskFlags,
			IPv4LatencyMS:       s.IPv4LatencyMS,
			IPv6LatencyMS:       s.IPv6LatencyMS,
			SpeedTier:           s.SpeedTier,
			IntelSource:         s.IntelSource,
			IntelCheckedAt:      s.IntelCheckedAt,
			LastProbedAt:        s.LastProbedAt,
			LastCheckedAt:       checkedAt,
			LastError:           s.LastError,
		})
	}
	return out
}
