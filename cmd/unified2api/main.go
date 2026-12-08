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
	"strings"
	"sync"
	"syscall"
	"time"

	"unified2api/internal/buildinfo"
	"unified2api/internal/hub"
	"unified2api/internal/providers/claude"
	"unified2api/internal/providers/opencode"
	"unified2api/internal/security"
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
		importOpenCode string
		importClaude   string
		importPairs    importPairSlice
		importForce    bool
		importOnly     bool
		showVersion    bool
	)

	fs.StringVar(&configPath, "config", "./config.json", "Path to unified2api config.json")
	fs.StringVar(&gatewayListen, "gateway-listen", "", "Override hub.gateway_listen")
	fs.StringVar(&webListen, "web-listen", "", "Override hub.webui_listen")
	fs.StringVar(&mirrorListen, "mirror-listen", "", "Override claude mirror listen address")
	fs.StringVar(&importOpenCode, "import-opencode", "", "Import opencode2api directory")
	fs.StringVar(&importClaude, "import-claude", "", "Import claude2api directory")
	fs.Var(&importPairs, "import", "Repeatable provider=path import specification")
	fs.BoolVar(&importForce, "import-force", false, "Overwrite existing config/database targets during import")
	fs.BoolVar(&importOnly, "import-only", false, "Run import and exit without starting servers")
	fs.BoolVar(&showVersion, "version", false, "Print version and exit")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if showVersion {
		fmt.Printf("unified2api %s\n", buildinfo.Version)
		return nil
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

	sources, err := collectImportSources(importOpenCode, importClaude, importPairs)
	if err != nil {
		return err
	}

	var store *hub.ConfigStore
	if len(sources) > 0 {
		importer := hub.NewImporter(map[hub.ProviderID]hub.ProviderImporterFunc{
			"opencode": opencode.ImportOpenCode,
			"claude":   claude.ImportClaude,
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
		return errors.New("-import-only requires at least one -import-opencode, -import-claude, or -import source")
	}

	if store == nil {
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

	registry := hub.NewRegistry()
	opencodeProv, err := opencode.NewProvider(store)
	if err != nil {
		return fmt.Errorf("initialize opencode provider: %w", err)
	}
	if err := registry.Register(opencodeProv); err != nil {
		return err
	}
	claudeProv, err := claude.NewProvider(store)
	if err != nil {
		_ = registry.ShutdownAll(context.Background())
		return fmt.Errorf("initialize claude provider: %w", err)
	}
	if err := registry.Register(claudeProv); err != nil {
		_ = registry.ShutdownAll(context.Background())
		return err
	}

	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = registry.ShutdownAll(shutdownCtx)
	}()

	store.RefreshRedactor(registry.AllSecrets()...)

	keys := hub.NewKeyStore(store)
	auth := hub.NewAuthManager(store, logger)
	updates := hub.NewUpdateChecker(registry, nil)
	mirrorBroker := hub.NewMirrorBroker(auth.VerifyAdminPassword)
	gatewayHandler := hub.NewGatewayRouter(store, registry, keys, logger)

	snap := store.Snapshot()
	effectiveGateway := strings.TrimSpace(gatewayListen)
	if effectiveGateway == "" {
		effectiveGateway = snap.Hub.GatewayListen
	}
	effectiveWebUI := strings.TrimSpace(webListen)
	if effectiveWebUI == "" {
		effectiveWebUI = snap.Hub.WebUIListen
	}
	effectiveWebUIEnabled := snap.Hub.WebUIEnabled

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
		Store:    store,
		Registry: registry,
		Auth:     auth,
		Keys:     keys,
		Updates:  updates,
		Mirror:   mirrorBroker,
		Gateway:  gatewayHandler,
		Logger:   logger,
		Effective: hub.EffectiveListeners{
			GatewayListen: effectiveGateway,
			WebUIListen:   effectiveWebUI,
			WebUIEnabled:  effectiveWebUIEnabled,
			Mirrors:       effectiveMirrors,
		},
		StartedAt: time.Now(),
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
	case serveErr = <-errCh:
		logger.Error("shutting down unified2api after listener failure", "error", serveErr)
	}
	shutdownHTTPServers(servers)
	return serveErr
}

func collectImportSources(opencodeDir, claudeDir string, extraPairs []string) ([]hub.ImportRequest, error) {
	var sources []hub.ImportRequest
	if v := normalizeImportDir(opencodeDir); v != "" {
		sources = append(sources, hub.ImportRequest{ProviderID: "opencode", SourceDir: v})
	}
	if v := normalizeImportDir(claudeDir); v != "" {
		sources = append(sources, hub.ImportRequest{ProviderID: "claude", SourceDir: v})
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
