// Package web provides the main web server implementation for the 3x-ui panel,
// including HTTP/HTTPS serving, routing, templates, and background job scheduling.
package web

import (
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"

	"github.com/SawaMEN/3x-ui/v3/internal/amneziawgnet"
	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/eventbus"
	"github.com/SawaMEN/3x-ui/v3/internal/externalvpn"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/sudoku"
	"github.com/SawaMEN/3x-ui/v3/internal/tuic"
	"github.com/SawaMEN/3x-ui/v3/internal/util/common"
	"github.com/SawaMEN/3x-ui/v3/internal/util/cronspec"
	systemswap "github.com/SawaMEN/3x-ui/v3/internal/util/swap"
	"github.com/SawaMEN/3x-ui/v3/internal/util/sys"
	"github.com/SawaMEN/3x-ui/v3/internal/util/uripath"
	"github.com/SawaMEN/3x-ui/v3/internal/web/controller"
	"github.com/SawaMEN/3x-ui/v3/internal/web/global"
	"github.com/SawaMEN/3x-ui/v3/internal/web/job"
	"github.com/SawaMEN/3x-ui/v3/internal/web/locale"
	"github.com/SawaMEN/3x-ui/v3/internal/web/middleware"
	"github.com/SawaMEN/3x-ui/v3/internal/web/network"
	"github.com/SawaMEN/3x-ui/v3/internal/web/runtime"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service/email"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service/panel"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service/tgbot"
	"github.com/SawaMEN/3x-ui/v3/internal/web/websocket"
)

//go:embed translation/*
var i18nFS embed.FS

// distFS embeds the Vite-built frontend (internal/web/dist/). Every user-facing
// HTML route is served straight out of this FS — the legacy Go
// templates and `web/assets/` tree are gone post-Phase 8.

//go:embed all:dist
var distFS embed.FS

var startTime = time.Now()

// cronPanicLogger adapts the package logger to cron's Printf-style logger so a
// panicking scheduled job is recovered and logged instead of crashing the panel.
type cronPanicLogger struct{}

func (cronPanicLogger) Printf(format string, args ...any) { logger.Errorf(format, args...) }

// wrapDistFS adapts the embedded `dist/` directory so it can be mounted
// as the panel's `/assets/` static route. Vite emits its bundled JS/CSS
// under `dist/assets/`; serving the FS rooted at `dist/assets` makes
// `/assets/<hash>.js` URLs resolve directly.
type wrapDistFS struct {
	embed.FS
}

func (f *wrapDistFS) Open(name string) (fs.File, error) {
	file, err := f.FS.Open("dist/assets/" + name)
	if err != nil {
		return nil, err
	}
	return &wrapAssetsFile{
		File: file,
	}, nil
}

type wrapAssetsFile struct {
	fs.File
}

func (f *wrapAssetsFile) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return &wrapAssetsFileInfo{
		FileInfo: info,
	}, nil
}

type wrapAssetsFileInfo struct {
	fs.FileInfo
}

func (f *wrapAssetsFileInfo) ModTime() time.Time {
	return startTime
}

// EmbeddedDist returns the embedded Vite-built frontend filesystem.
// Controllers serve their HTML out of this FS via the dist-page handler
// installed in NewEngine().
func EmbeddedDist() embed.FS {
	return distFS
}

// Server represents the main web server for the 3x-ui panel with controllers, services, and scheduled jobs.
type Server struct {
	httpServer *http.Server
	listener   net.Listener

	index *controller.IndexController
	panel *controller.XUIController
	api   *controller.APIController
	ws    *controller.WebSocketController

	xrayService    service.CoreService
	settingService service.SettingService
	tgbotService   tgbot.Tgbot

	wsHub *websocket.Hub

	bus          *eventbus.Bus
	cron         *cron.Cron
	startupTasks sync.WaitGroup

	ctx    context.Context
	cancel context.CancelFunc
}

// NewServer creates a new web server instance with a cancellable context.
func NewServer(providers ...service.SubLinkProvider) *Server {
	if len(providers) > 0 && providers[0] != nil {
		service.RegisterSubLinkProvider(providers[0])
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		ctx:    ctx,
		cancel: cancel,
	}
}

func (s *Server) isDirectHTTPSConfigured() bool {
	certFile, certErr := s.settingService.GetCertFile()
	keyFile, keyErr := s.settingService.GetKeyFile()
	if certErr != nil || keyErr != nil || certFile == "" || keyFile == "" {
		return false
	}
	_, err := tls.LoadX509KeyPair(certFile, keyFile)
	return err == nil
}

// initRouter initializes Gin, registers middleware, templates, static
// assets, controllers and returns the configured engine.
func (s *Server) initRouter() (*gin.Engine, error) {
	if config.IsDebug() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	engine := gin.New()
	engine.Use(middleware.RequestFailures(), middleware.Recovery())
	if config.IsDebug() {
		engine.Use(gin.LoggerWithConfig(gin.LoggerConfig{
			Skip: func(c *gin.Context) bool {
				return strings.HasSuffix(c.Request.URL.Path, "/panel/api/server/vk-turn-proxy/vk-auth/callback")
			},
		}))
	}
	directHTTPS := s.isDirectHTTPSConfigured()
	panelPort, err := s.settingService.GetPort()
	if err != nil {
		return nil, err
	}
	panelPortOverride := 0
	if port, configured, err := config.GetPortOverride(); configured && err == nil {
		panelPort = port
		panelPortOverride = port
	}
	panelInstance := strconv.FormatInt(time.Now().UnixNano(), 10)
	engine.Use(func(c *gin.Context) {
		c.Header("X-Panel-Instance", panelInstance)
		c.Set("panel_instance", panelInstance)
		c.Set("panel_port_override", panelPortOverride)
	})
	sendHSTS := directHTTPS && !config.IsSkipHSTS()
	engine.Use(middleware.SecurityHeadersMiddleware(sendHSTS))

	// Cap request bodies on state-changing requests so a stolen session/API
	// token or a buggy client can't force large allocations or long DB
	// transactions via bulk create/attach/import endpoints. GET/HEAD/OPTIONS
	// carry no body and are left untouched. Database restore legitimately accepts
	// large backups and streams them to disk, so only its exact route suffix is
	// exempt. Follow-up: make the limit a setting.
	const maxRequestBodyBytes = 10 << 20 // 10 MiB
	engine.Use(middleware.MaxBodyBytes(maxRequestBodyBytes, "/panel/api/server/importDB"))

	webDomain, err := s.settingService.GetWebDomain()
	if err != nil {
		return nil, err
	}

	if webDomain != "" {
		engine.Use(middleware.DomainValidatorMiddleware(webDomain))
	}

	secret, err := s.settingService.GetSecret()
	if err != nil {
		return nil, err
	}

	basePath, err := s.settingService.GetBasePath()
	if err != nil {
		return nil, err
	}
	engine.Use(middleware.RootRedirect(s.settingService.GetRootRedirectURL, func(c *gin.Context) bool {
		path := c.Request.URL.Path
		if basePath != "/" {
			if path == strings.TrimRight(basePath, "/") || strings.HasPrefix(path, basePath) {
				return true
			}
		} else {
			// SPA document URLs can be handled by NoRoute rather than a
			// registered Gin route. Do not redirect them to the decoy.
			for _, prefix := range []string{
				"/panel", "/login", "/logout", "/api", "/csrf-token",
				"/getTwoFactorEnable", "/bus", "/ws", "/assets",
			} {
				if path == prefix || strings.HasPrefix(path, prefix+"/") {
					return true
				}
			}
		}
		// Imported Hiddify subscriptions also use the panel's NoRoute.
		// Read the current aliases so changing them needs no panel restart.
		aliases, err := s.settingService.GetHiddifyLegacySubscriptionAliases()
		if err != nil {
			return true // Fail closed: never leak a subscription URL.
		}
		for _, alias := range aliases {
			prefix := "/" + strings.Trim(alias.Path, "/")
			if prefix != "/" && (path == prefix || strings.HasPrefix(path, prefix+"/")) {
				return true
			}
		}
		return false
	}))
	// Set the deadline before gzip wraps the response writer: its wrapper does
	// not expose the underlying writer to http.ResponseController.
	engine.Use(middleware.SniScanDeadline(basePath + "panel/api/server/scanRealityTargets"))
	engine.Use(middleware.CoreManagementDeadline(basePath + "panel/api/setting/cores/"))
	engine.Use(gzip.Gzip(gzip.DefaultCompression))
	assetsBasePath := basePath + "assets/"

	store := cookie.NewStore(secret)
	// Configure default session cookie options, including expiration (MaxAge)
	sessionOptions := sessions.Options{
		Path:     uripath.CookiePath(basePath),
		HttpOnly: true,
		Secure:   directHTTPS,
		SameSite: http.SameSiteLaxMode,
	}
	if sessionMaxAge, err := s.settingService.GetSessionMaxAge(); err == nil && sessionMaxAge > 0 {
		sessionOptions.MaxAge = sessionMaxAge * 60 // minutes -> seconds
	}
	store.Options(sessionOptions)
	engine.Use(sessions.Sessions("3x-ui", store))
	engine.Use(func(c *gin.Context) {
		c.Set("base_path", basePath)
		c.Set("panel_port", panelPort)
		c.Set("panel_tls", directHTTPS)
	})
	engine.Use(func(c *gin.Context) {
		uri := c.Request.RequestURI
		if strings.HasPrefix(uri, assetsBasePath) {
			c.Header("Cache-Control", "max-age=31536000")
		}
	})

	// init i18n — still used by backend strings (errors, log messages,
	// SubPage menu entries) even though the Go template engine is gone.
	err = locale.InitLocalizer(i18nFS, &s.settingService)
	if err != nil {
		return nil, err
	}

	engine.Use(locale.LocalizerMiddleware())

	// `/assets/` serves the Vite-built bundle. In dev we pull from disk
	// so the Vite watcher's incremental rebuilds show up without
	// restarting the binary; in prod we serve the embedded dist FS
	// rooted at `dist/assets/`.
	if config.IsDebug() {
		engine.StaticFS(basePath+"assets", http.FS(os.DirFS("internal/web/dist/assets")))
	} else {
		engine.StaticFS(basePath+"assets", http.FS(&wrapDistFS{FS: distFS}))
	}

	// Hand the embedded `dist/` filesystem to the controller package
	// before any HTML-serving controller is constructed. Phase 8
	// cutover: every HTML route reads from internal/web/dist/ instead of
	// rendering a legacy template.
	controller.SetDistFS(distFS)

	g := engine.Group(basePath)
	g.GET("/manifest.webmanifest", controller.ServePWAManifest)
	g.GET("/pwa-register.js", controller.ServePWARegister)
	g.GET("/service-worker.js", controller.ServePWAServiceWorker)
	g.GET("/icons/:name", controller.ServePWAIcon)

	g.GET("/bus/:token", controller.ServeManagerSubscription)
	s.index = controller.NewIndexController(g)
	s.panel = controller.NewXUIController(g)
	s.api = controller.NewAPIController(g, s.settingService)

	// Initialize WebSocket hub
	s.wsHub = websocket.NewHub()
	go s.wsHub.Run()

	// Initialize WebSocket controller — service owns per-connection pumps,
	// controller is HTTP-layer only (auth + upgrade).
	s.ws = controller.NewWebSocketController(panel.NewWebSocketService(s.wsHub))
	// Register WebSocket route with basePath (g already has basePath prefix)
	g.GET("/ws", s.ws.HandleWebSocket)

	// Chrome DevTools endpoint for debugging web apps
	engine.GET("/.well-known/appspecific/com.chrome.devtools.json", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{})
	})

	// Let unknown panel document routes fall back to the SPA shell, while every
	// non-SPA miss still returns a hard 404.
	engine.NoRoute(func(c *gin.Context) {
		if subServer := global.GetSubServer(); subServer != nil && subServer.ServeLegacySubscription(c.Writer, c.Request) {
			c.Abort()
			return
		}
		if s.panel.HandleNoRoutePanelSPA(c) {
			return
		}
		c.AbortWithStatus(http.StatusNotFound)
	})

	return engine, nil
}

// Background-job cadences. Centralized here as the single tuning surface; the
// native config applies use a short cadence with a batch/overlap guard. Follow-up:
// make these configurable via settings, add per-tick jitter to de-synchronize
// fleet load, skip expensive jobs when no WebSocket clients are connected or
// node/xray state is unchanged, and export per-job duration/skipped/error
// counters.
const (
	cadenceXrayRunning    = "@every 3s"
	cadenceXrayRestart    = "@every 30s"
	cadenceNativeApply    = "@every 1s"
	cadenceXrayTraffic    = "@every 5s"
	cadenceMtproto        = "@every 10s"
	cadenceAmneziaWG      = "@every 10s"
	cadenceTuic           = "@every 10s"
	cadenceMieru          = "@every 10s"
	cadenceSudoku         = "@every 10s"
	cadenceClientIPScan   = "@every 10s"
	cadenceNodeHeartbeat  = "@every 5s"
	cadenceNodeTraffic    = "@every 5s"
	cadenceOutboundSub    = "@every 5m"
	cadenceReapOrphans    = "@every 5m"
	cadenceRemoteRouting  = "@every 5m"
	cadenceXrayLogPrune   = "@every 1m"
	cadenceDomainActivity = "@every 3s"
	cadenceCheckHash      = "@every 2m"
	// cpu.Percent samples over a full minute (blocking), so a finer cadence just
	// stacks overlapping samplers; subscribers rate-limit alerts to 1/min anyway.
	cadenceCPUAlarm    = "@every 1m"
	cadenceMemoryAlarm = "@every 1m"
)

// startTask schedules background jobs (Xray checks, traffic jobs, cron
// jobs) which the panel relies on for periodic maintenance and monitoring.
func (s *Server) startTask(restartXray bool, loc *time.Location) {
	coreType, coreErr := s.settingService.GetCoreType()
	if coreErr != nil {
		logger.Warning("get selected core failed, falling back to Xray:", coreErr)
		coreType = service.CoreTypeXray
	}
	useXray := !service.IsNativeCore(coreType)
	if useXray {
		if restartXray {
			if err := s.xrayService.RestartXray(true); err != nil {
				logger.Warning("start xray failed:", err)
			}
		}
	} else if restartXray {
		singBoxService := service.SelectedNativeCore()
		if singBoxService.Installed() {
			if err := singBoxService.Restart(s.ctx); err != nil {
				logger.Warning("start ", coreType, " failed:", err)
			}
		} else {
			logger.Warning(coreType, " is selected but not installed; leaving core stopped")
		}
	}
	// Keep the scheduler core-agnostic: the operator can switch engines
	// without restarting the panel. The watchdog selects the persisted core on
	// every tick, while each traffic collector cheaply no-ops when unselected.
	_, _ = s.cron.AddJob(cadenceXrayRunning, job.NewCheckXrayRunningJob())

	// XrayTrafficJob is core-aware: it polls Xray when Xray is selected and
	// sing-box (including online presence) when sing-box is selected. Keep a
	// single consumer of sing-box delta events so traffic cannot be split
	// between two same-cadence cron callbacks.
	_, _ = s.cron.AddJob(cadenceXrayTraffic, job.NewXrayTrafficJob())

	// Xray has a separate pending-restart flag used by hot-apply paths.
	// This can remain scheduled even while sing-box is selected: ApplyPendingRestart
	// is inert unless an Xray mutation has explicitly armed the flag.
	_, _ = s.cron.AddFunc(cadenceXrayRestart, func() {
		s.xrayService.ApplyPendingRestart()
	})
	// Native configuration changes converge promptly, without a restart per user.
	// The apply guard suppresses overlapping ticks and active mutation batches.
	_, _ = s.cron.AddFunc(cadenceNativeApply, func() {
		service.SelectedNativeCore().ApplyPendingRestart(s.ctx)
	})

	// Reconcile mtproto (mtg) sidecars and scrape their traffic
	mtJob := job.NewMtprotoJob(s.ctx)
	scheduleStartupJob(s.cron, cadenceMtproto, mtJob, s.runStartupTask)
	// WEB reconciliation may issue certificates; it has its own tracked job
	// so traffic polling stays independent and shutdown joins both workers.
	scheduleStartupJob(s.cron, cadenceMtproto, job.NewMtprotoWebJob(s.ctx), s.runStartupTask)

	// Reconcile embedded AmneziaWG interfaces; traffic rides Xray's own stats
	awgJob := job.NewAmneziaWGJob()
	scheduleStartupJob(s.cron, cadenceAmneziaWG, awgJob, s.runStartupTask)

	tuicJob := job.NewTuicJob()
	scheduleStartupJob(s.cron, cadenceTuic, tuicJob, s.runStartupTask)

	externalJob := job.NewExternalVPNJob()
	scheduleStartupJob(s.cron, "@every 10s", externalJob, s.runStartupTask)

	mieruJob := job.NewMieruJob()
	scheduleStartupJob(s.cron, cadenceMieru, mieruJob, s.runStartupTask)

	sudokuJob := job.NewSudokuJob(s.ctx)
	scheduleStartupJob(s.cron, cadenceSudoku, sudokuJob, s.runStartupTask)

	// check client ips from log file every 10 sec
	_, _ = s.cron.AddJob(cadenceClientIPScan, job.NewCheckClientIpJob())
	// Capture short-lived site connections even when the activity dialog is closed.
	_, _ = s.cron.AddJob(cadenceDomainActivity, job.NewDomainActivityJob())

	_, _ = s.cron.AddJob(cadenceNodeHeartbeat, job.NewNodeHeartbeatJob())

	_, _ = s.cron.AddJob(cadenceNodeTraffic, job.NewNodeTrafficSyncJob())

	// Keep the VK TURN sidecar reconciled with the saved inbounds. It is not
	// part of Xray, so its lifecycle is managed independently.
	_, _ = s.cron.AddFunc("@every 5s", func() {
		if err := service.VKTurnProxyRuntime().ReconcileClientPeers(); err != nil {
			logger.Debug("vk-turn-proxy reconcile client peers:", err)
		}
		if err := service.VKTurnProxyRuntime().EnsureRunning(); err != nil {
			logger.Debug("vk-turn-proxy ensure running:", err)
		}
	})

	// Outbound subscription auto-refresh (respects per-sub updateInterval)
	_, _ = s.cron.AddJob(cadenceOutboundSub, job.NewOutboundSubscriptionJob(s.ctx))
	_, _ = s.cron.AddJob("@every 1m", job.NewRoutingCatalogJob(s.ctx))
	_, _ = s.cron.AddJob("@every 10s", job.NewOutboundAutoBalancerJob(s.ctx))

	_, _ = s.cron.AddJob(cadenceReapOrphans, job.NewReapSyncOrphansJob())

	// Warm permanent routing URLs immediately and refresh them outside the
	// latency-sensitive subscription request path.
	remoteRoutingJob := job.NewRemoteRoutingJob(s.ctx)
	scheduleStartupJob(s.cron, cadenceRemoteRouting, remoteRoutingJob, s.runStartupTask)

	// check client ips from log file every day
	_, _ = s.cron.AddJob("@daily", job.NewClearLogsJob())
	_, _ = s.cron.AddJob(cadenceXrayLogPrune, job.NewPruneXrayLogsJob())
	_, _ = s.cron.AddJob("@hourly", job.NewWarpIpJob())

	// Inbound traffic reset jobs
	// Run every hour
	_, _ = s.cron.AddJob("@hourly", job.NewPeriodicTrafficResetJob("hourly", loc))
	// Run once a day, midnight
	_, _ = s.cron.AddJob("@daily", job.NewPeriodicTrafficResetJob("daily", loc))
	// Run once a week, midnight between Sat/Sun
	_, _ = s.cron.AddJob("@weekly", job.NewPeriodicTrafficResetJob("weekly", loc))
	// Check monthly reset days at midnight
	_, _ = s.cron.AddJob("@daily", job.NewPeriodicTrafficResetJob("monthly", loc))

	// LDAP sync scheduling
	if ldapEnabled, _ := s.settingService.GetLdapEnable(); ldapEnabled {
		runtime, _ := s.settingService.GetLdapSyncCron()
		// job has zero-value services with method receivers that read settings on demand
		scheduleSettingJob(s.cron, "LDAP sync", runtime, "@every 1m", job.NewLdapSyncJob())
	}

	// Telegram-bot–dependent jobs: periodic stats report + callback-hash cleanup.
	isTgbotenabled, err := s.settingService.GetTgbotEnabled()
	if (err == nil) && isTgbotenabled {
		runtime, err := s.settingService.GetTgbotRuntime()
		if err != nil {
			logger.Warningf("Telegram notify: failed to load runtime: %v", err)
		}
		scheduleSettingJob(s.cron, "Telegram notify", runtime, "@daily", job.NewStatsNotifyJob())
		// Weekly MTProto-only traffic deltas, Monday 10:00 server time.
		_, _ = s.cron.AddJob("0 0 10 * * 1", job.NewTelemtWeeklyReportJob())

		// check for Telegram bot callback query hash storage reset
		_, _ = s.cron.AddJob(cadenceCheckHash, job.NewCheckHashStorageJob())
	}

	// CPU monitor publishes cpu.high events; register it whenever any notifier
	// (Telegram or Email) wants them, independent of the Telegram bot being on.
	if s.cpuAlarmWanted() {
		_, _ = s.cron.AddJob(cadenceCPUAlarm, job.NewCheckCpuJobWithContext(s.ctx))
	}
	// Memory monitor publishes memory.high events; register it whenever any notifier wants them.
	if s.memoryAlarmWanted() {
		_, _ = s.cron.AddJob(cadenceMemoryAlarm, job.NewCheckMemJob())
	}

	if mins := sys.MemoryReleaseIntervalMinutes(); mins > 0 {
		_, _ = s.cron.AddJob(fmt.Sprintf("@every %dm", mins), job.NewMemoryReleaseJob())
		s.runDelayedStartupTask(time.Minute, job.NewMemoryReleaseJob().Run)
	}
}

// cpuAlarmWanted reports whether any notifier is configured to receive cpu.high
// alerts, so the minute-long blocking CPU sampler only runs when it's needed.
func (s *Server) cpuAlarmWanted() bool {
	wants := func(events string, threshold int) bool {
		if threshold <= 0 {
			return false
		}
		for e := range strings.SplitSeq(events, ",") {
			if strings.TrimSpace(e) == string(eventbus.EventCPUHigh) {
				return true
			}
		}
		return false
	}
	if on, _ := s.settingService.GetTgbotEnabled(); on {
		events, _ := s.settingService.GetTgEnabledEvents()
		cpu, _ := s.settingService.GetTgCpu()
		if wants(events, cpu) {
			return true
		}
	}
	if on, _ := s.settingService.GetSmtpEnable(); on {
		events, _ := s.settingService.GetSmtpEnabledEvents()
		cpu, _ := s.settingService.GetSmtpCpu()
		if wants(events, cpu) {
			return true
		}
	}
	return false
}

// memoryAlarmWanted reports whether any notifier is configured to receive memory.high alerts.
func (s *Server) memoryAlarmWanted() bool {
	wants := func(events string, threshold int) bool {
		if threshold <= 0 {
			return false
		}
		for e := range strings.SplitSeq(events, ",") {
			if strings.TrimSpace(e) == string(eventbus.EventMemoryHigh) {
				return true
			}
		}
		return false
	}
	if on, _ := s.settingService.GetTgbotEnabled(); on {
		events, _ := s.settingService.GetTgEnabledEvents()
		mem, _ := s.settingService.GetTgMemory()
		if wants(events, mem) {
			return true
		}
	}
	if on, _ := s.settingService.GetSmtpEnable(); on {
		events, _ := s.settingService.GetSmtpEnabledEvents()
		mem, _ := s.settingService.GetSmtpMemory()
		if wants(events, mem) {
			return true
		}
	}
	return false
}

// Start initializes and starts the web server with configured settings, routes, and background jobs.
func (s *Server) Start() (err error) {
	return s.start(true, true)
}

func (s *Server) StartPanelOnly() (err error) {
	return s.start(false, true)
}

func (s *Server) start(restartXray bool, startTgBot bool) (err error) {
	// This is an anonymous function, no function name
	defer func() {
		if err != nil {
			_ = s.Stop()
		}
	}()

	loc, err := s.settingService.GetTimeLocation()
	if err != nil {
		return err
	}
	service.StartTrafficWriter()

	// SkipIfStillRunning stops a slow job (e.g. the 5s traffic poll on a large
	// install) from overlapping itself: two concurrent runs of the same job race
	// the shared xrayAPI — leaking a grpc connection — and the StatsLastValues
	// map, whose concurrent write is a fatal runtime throw cron.Recover can't
	// catch. cron.Recover then logs any panic and keeps the scheduler alive.
	s.cron = cron.New(
		cron.WithLocation(loc),
		cron.WithSeconds(),
		cron.WithChain(
			cron.SkipIfStillRunning(cron.DiscardLogger),
			cron.Recover(cron.PrintfLogger(cronPanicLogger{})),
		),
	)
	s.cron.Start()

	// Wire the inbound-runtime manager once so InboundService can route
	// add/update/delete to either the local xray or a remote node panel.
	// The closures bridge into CoreService (which owns the running xray
	// process state) without forcing the runtime package to import service.
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{
		RestartCore: func(ctx context.Context) error {
			kind, err := s.settingService.GetCoreType()
			if err != nil {
				return err
			}
			if service.IsNativeCore(kind) {
				return service.SelectedNativeCore().Restart(ctx)
			}
			return s.xrayService.RestartXray(false)
		},
		CoreType: func() string {
			// Only a confirmed Xray selection may start an embedded TUIC listener.
			core, _ := s.settingService.GetCoreType()
			return core
		},
		RequestConfigApply: func(ctx context.Context) error {
			core, err := s.settingService.GetCoreType()
			if err != nil {
				return err
			}
			if service.IsNativeCore(core) {
				service.SelectedNativeCore().SetToNeedRestart()
				return nil
			}
			s.xrayService.SetToNeedRestart()
			return nil
		},
		SetNeedRestart: func() {
			core, err := s.settingService.GetCoreType()
			if err == nil && service.IsNativeCore(core) {
				service.SelectedNativeCore().SetToNeedRestart()
				return
			}
			s.xrayService.SetToNeedRestart()
		},
	}))
	runtime.GetManager().SetNodeEgressResolver(&s.settingService)
	// Supply the master client certificate for nodes in mtls mode. Issued lazily
	// from the node CA on first use; runtime stays free of a service import.
	runtime.SetMasterClientCertProvider(func() (tls.Certificate, error) {
		ck, err := s.settingService.EnsureMasterClientCert()
		if err != nil {
			return tls.Certificate{}, err
		}
		return tls.X509KeyPair(ck.CertPEM, ck.KeyPEM)
	})

	engine, err := s.initRouter()
	if err != nil {
		return err
	}

	certFile, err := s.settingService.GetCertFile()
	if err != nil {
		return err
	}
	keyFile, err := s.settingService.GetKeyFile()
	if err != nil {
		return err
	}
	listen, err := s.settingService.GetListen()
	if err != nil {
		return err
	}
	port, err := s.settingService.GetPort()
	if err != nil {
		return err
	}
	if envPort, configured, envErr := config.GetPortOverride(); configured {
		if envErr != nil {
			logger.Warning("Ignoring invalid XUI_PORT; using configured web port:", port, envErr)
		} else {
			port = envPort
			logger.Info("Using XUI_PORT override for web panel port:", port)
		}
	}
	listenAddr := net.JoinHostPort(listen, strconv.Itoa(port))
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", listenAddr)
	if err != nil {
		return err
	}
	secure := false
	if certFile != "" || keyFile != "" {
		cert, err := network.NewFileCertificate(certFile, keyFile)
		if err == nil {
			secure = true
			c := &tls.Config{
				GetCertificate: service.DomainFrontTLS(cert.GetCertificate, listen, port),
				NextProtos:     []string{"h2", "http/1.1", "acme-tls/1"},
			}
			// Opt-in node mTLS: when a trust CA is configured, request and verify
			// client certs (VerifyClientCertIfGiven keeps browsers working). With
			// no CA the listener is unchanged.
			pool, perr := s.settingService.NodeMtlsClientCAPool()
			switch {
			case errors.Is(perr, service.ErrNodeMtlsTrustBundleInvalid):
				logger.Error("Node mTLS is configured but its trust bundle will not parse, so client certificates are not accepted:", perr)
			case perr != nil:
				logger.Error("Node mTLS trust bundle could not be read, so client certificates are not accepted:", perr)
			}
			if pool != nil {
				applyNodeMtls(c, pool)
				logger.Info("Node mTLS enabled: verifying client certificates for the node API")
			}
			listener = network.NewAutoHttpsListener(listener)
			listener = tls.NewListener(listener, c)
			logger.Info("Web server running HTTPS on", listener.Addr())
		} else {
			logger.Error("Error loading certificates:", err)
			logger.Info("Web server running HTTP on", listener.Addr())
		}
	} else {
		logger.Info("Web server running HTTP on", listener.Addr())
	}
	s.listener = listener

	s.httpServer = &http.Server{
		ErrorLog:          logger.StandardLogger(),
		Handler:           service.DomainFrontPanelHandler(engine, listen, port, secure),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	s.httpServer.Protocols = new(http.Protocols)
	s.httpServer.Protocols.SetHTTP1(true)
	s.httpServer.Protocols.SetHTTP2(true)

	go s.serveHTTP(s.httpServer, listener)

	// Create event bus before startTask so jobs can use it
	s.bus = eventbus.New(eventbus.DefaultBufferSize)
	service.SetEventBus(s.bus)
	job.EventBus = s.bus
	tgbot.EventBus = s.bus

	// Register email subscriber (always — it checks smtpEnable at runtime)
	emailService := email.NewEmailService(s.settingService)
	emailSub := email.NewSubscriber(s.settingService, emailService)
	s.bus.Subscribe("email-notifier", emailSub.HandleEvent)

	// Wire email service to controller for test endpoint
	controller.SetEmailService(emailService)

	inboundService := &service.InboundService{}
	// Wire sing-box to the same initialized inbound service used by the panel.
	// Do not construct a second empty InboundService: it would lose the panel's
	// client/runtime state and make generated sing-box configs incomplete.
	service.SetSingBoxDependencies(inboundService, &s.settingService)
	if err := systemswap.Ensure(s.ctx); err != nil && !errors.Is(err, systemswap.ErrUnsupported) {
		logger.Warning("restore managed swap/zram state failed:", err)
	}
	// Wire Telegram test function to controller
	controller.SetTestTgFunc(func() error {
		if !s.tgbotService.IsRunning() {
			return fmt.Errorf("telegram bot is not running (check token and chat ID)")
		}
		if err := s.tgbotService.TestConnection(); err != nil {
			return fmt.Errorf("telegram API test failed: %w", err)
		}
		s.tgbotService.SendMsgToTgbotAdmins("✅ Test message from 3x-ui")
		return nil
	})

	controller.SetTgBotCapsFunc(func() (controller.TgBotCapabilities, error) {
		caps, err := s.tgbotService.Capabilities()
		return controller.TgBotCapabilities{InlineEnabled: caps.InlineEnabled, GroupPrivacy: caps.GroupPrivacy, Username: caps.Username, Running: caps.Running}, err
	})
	controller.SetReloadTgbotFunc(func() {
		enabled, err := s.settingService.GetTgbotEnabled()
		if err != nil || !enabled {
			if s.tgbotService.IsRunning() {
				s.tgbotService.Stop()
			}
			if s.bus != nil {
				s.bus.Unsubscribe("tg-notifier")
			}
			return
		}
		// Start() stops any previous receiver first, so it is safe whether or not the bot is already running.
		tgBot := s.tgbotService.NewTgbot()
		if startErr := tgBot.Start(i18nFS); startErr != nil {
			logger.Warning("reload Telegram bot failed:", startErr)
			return
		}
		if s.bus != nil {
			s.bus.Subscribe("tg-notifier", s.tgbotService.HandleEvent)
		}
	})

	s.startTask(restartXray, loc)

	if startTgBot {
		isTgbotenabled, err := s.settingService.GetTgbotEnabled()
		if (err == nil) && isTgbotenabled {
			tgBot := s.tgbotService.NewTgbot()
			_ = tgBot.Start(i18nFS)
			// Subscribe Telegram notifications for event bus
			s.bus.Subscribe("tg-notifier", s.tgbotService.HandleEvent)
		}
	}

	s.api.StartBackground(s.ctx)

	return nil
}

// Stop gracefully shuts down the web server, stops Xray, cron jobs, and Telegram bot.
func (s *Server) Stop() error {
	return s.stop(true, true)
}

func (s *Server) StopPanelOnly() error {
	return s.stop(false, true)
}

func (s *Server) stop(stopXray bool, stopTgBot bool) error {
	var err1, err2 error
	err1 = s.closeHTTP()
	s.cancel()
	if s.wsHub != nil {
		s.wsHub.Stop()
	}
	waitCtx := context.Background()
	if !stopXray {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(waitCtx, 5*time.Second)
		defer cancel()
	}
	var cronDone <-chan struct{}
	if s.cron != nil {
		cronDone = s.cron.Stop().Done()
	}
	if s.api != nil {
		err1 = common.Combine(err1, waitPanelTask(waitCtx, "API workers", s.api.WaitBackground))
	}
	err1 = common.Combine(err1, waitPanelTask(waitCtx, "initial jobs", s.startupTasks.Wait))
	// A last reconcile tick may start sidecars. Join every producer, including
	// retired panel workers, before stopping the process-wide managers.
	if cronDone != nil {
		err1 = common.Combine(err1, waitPanelTask(waitCtx, "scheduled jobs", func() { <-cronDone }))
	}
	if stopXray {
		retiredPanelTasks.Wait()
	}
	if stopXray {
		// Join producers above, then snapshot live sidecars before their metrics and
		// counters disappear. Accounting-only replay cannot resurrect a runtime.
		if err := job.StopSidecarsWithTraffic(); err != nil {
			logger.Warning("persist final sidecar traffic before shutdown failed:", err)
			err2 = common.Combine(err2, err)
		}
	}
	if stopXray {
		if coreType, _ := s.settingService.GetCoreType(); service.IsNativeCore(coreType) {
			_ = service.SelectedNativeCore().Stop(s.ctx)
		} else {
			_ = s.xrayService.StopXray()
		}
		amneziawgnet.GetManager().StopAll()
		tuic.GetManager().StopAll()
		externalvpn.KeepOutbounds(nil)
		sudoku.GetManager().StopAll()
		amneziawgnet.GetOutboundManager().StopAll()
	}
	if stopXray {
		if err := service.VKTurnProxyRuntime().ShutdownForRestart(); err != nil {
			logger.Warning("vk-turn-proxy shutdown failed:", err)
		}
	}
	if stopXray {
		if err := job.NewTuicJob().FlushStoppedTraffic(); err != nil {
			logger.Warning("persist final TUIC traffic on shutdown failed:", err)
			err2 = common.Combine(err2, err)
		}
	}
	if stopXray {
		if err := s.xrayService.StopXray(); err != nil {
			err2 = common.Combine(err2, err)
		}
	}
	if s.bus != nil {
		err1 = common.Combine(err1, waitPanelTask(waitCtx, "notification handlers", s.bus.Stop))
	}
	if err := service.PersistSystemMetrics(); err != nil {
		logger.Warning("persist system metrics on shutdown failed:", err)
	}
	if stopXray {
		service.StopTrafficWriter()
	}
	if stopTgBot && s.tgbotService.IsRunning() {
		s.tgbotService.Stop()
	}
	return common.Combine(err1, err2)
}

// GetCtx returns the server's context for cancellation and deadline management.
func (s *Server) GetCtx() context.Context {
	return s.ctx
}

// GetCron returns the server's cron scheduler instance.
func (s *Server) GetCron() *cron.Cron {
	return s.cron
}

// GetWSHub returns the WebSocket hub instance.
func (s *Server) GetWSHub() any {
	return s.wsHub
}

func (s *Server) RestartXray() error {
	return s.xrayService.RestartXray(true)
}

// scheduleSettingJob schedules j on an admin-typed spec, running it on fallback
// when the spec is empty or a legacy value that no longer parses.
func scheduleSettingJob(c *cron.Cron, name, spec, fallback string, j cron.Job) cron.EntryID {
	if strings.TrimSpace(spec) == "" {
		logger.Warningf("%s: schedule is empty, using default %s", name, fallback)
		spec = fallback
	}
	schedule, err := cronspec.Parse(spec)
	if err != nil {
		logger.Warningf("%s: %v; using default %s", name, err, fallback)
		spec = fallback
		if schedule, err = cronspec.Parse(fallback); err != nil {
			logger.Errorf("%s: default schedule %q: %v", name, fallback, err)
			return 0
		}
	}
	logger.Infof("%s scheduled, run at %s", name, spec)
	return c.Schedule(schedule, j)
}

// Initial and periodic runs share cron's panic recovery and overlap guard.
func scheduleStartupJob(c *cron.Cron, spec string, j cron.Job, runners ...func(func())) cron.EntryID {
	id, err := c.AddJob(spec, j)
	if err != nil {
		logger.Errorf("schedule startup job %q: %v", spec, err)
		return 0
	}
	run := c.Entry(id).WrappedJob.Run
	if len(runners) > 0 && runners[0] != nil {
		runners[0](run)
	} else {
		go run()
	}
	return id
}
