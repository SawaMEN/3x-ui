package sub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"

	"github.com/SawaMEN/3x-ui/v3/internal/coremodel"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/logger"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service"
)

const (
	subMihomoPath      = "/mihomo/"
	subClashLegacyPath = "/clash-legacy/"
)

// writeSubError translates a service-layer result into an HTTP response.
// A nil error with no rows means the subId doesn't match anything (deleted
// client, never-existed id) and becomes 404. A real error becomes 500. No
// body — VPN clients only look at the status.
func writeSubError(c *gin.Context, err error) {
	if err == nil {
		c.Status(http.StatusNotFound)
		return
	}
	logger.Warningf("Subscription request failed (error=%T)", err)
	c.Status(http.StatusInternalServerError)
}

// cachedSubTemplate holds a parsed custom subscription template together with
// the modification time of the file it was parsed from, so the cache can be
// invalidated when an admin edits the template on disk.
type cachedSubTemplate struct {
	tmpl    *template.Template
	modTime time.Time
}

// SUBController handles HTTP requests for subscription links and JSON configurations.
type SUBController struct {
	liveFormats         bool
	subFormatMode       string
	subDefaultFormat    string
	subTitle            string
	subSupportUrl       string
	subProfileMode      string
	subProfileUrl       string
	subAnnounce         string
	subEnableRouting    bool
	subRoutingRules     string
	subJsonRoutingRules string
	subHideSettings     bool
	happConfig          HappConfig

	subIncyEnableRouting bool
	subIncyRoutingRules  string

	subPath            string
	subJsonPath        string
	subClashPath       string
	subClashAutoDetect bool
	clashUserAgent     *regexp.Regexp
	jsonAutoDetect     bool
	jsonUserAgent      *regexp.Regexp
	jsonAlwaysArray    bool
	jsonEnabled        bool
	clashEnabled       bool
	subEncrypt         bool
	updateInterval     string

	subService      *SubService
	subJsonService  *SubJsonService
	subClashService *SubClashService
	clientService   service.ClientService
	settingService  service.SettingService

	subTemplateMu    sync.RWMutex
	subTemplateCache map[string]*cachedSubTemplate

	releaseSettingsCache func()
}

type subControllerConfig struct {
	liveFormats      bool
	subFormatMode    string
	subDefaultFormat string
	subPath          string
	subJsonPath      string
	subClashPath     string

	subClashAutoDetect     bool
	subClashUserAgentRegex string
	subJsonAutoDetect      bool
	subJsonUserAgentRegex  string
	subJsonAlwaysArray     bool
	subJsonEnabled         bool
	subClashEnabled        bool

	subEncrypt     bool
	remarkTemplate string
	updateInterval string

	subJsonMux            string
	subJsonRules          string
	subJsonRoutingRules   string
	subJsonDns            string
	subJsonFinalMask      string
	subJsonObservatory    string
	subClashEnableRouting bool
	subClashRules         string
	subClashRemoteDNS     bool

	subTitle         string
	subSupportURL    string
	subProfileMode   string
	subProfileURL    string
	subAnnounce      string
	subEnableRouting bool
	subRoutingRules  string
	subHideSettings  bool
	happConfig       HappConfig

	subIncyEnableRouting bool
	subIncyRoutingRules  string
}

func WithSUBFormats(mode, defaultFormat string) SUBControllerOption {
	return func(config *subControllerConfig) {
		config.subFormatMode = mode
		config.subDefaultFormat = defaultFormat
	}
}

type SUBControllerOption func(*subControllerConfig)

func WithSUBPath(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subPath = value }
}

func WithSUBJsonPath(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonPath = value }
}

func WithSUBClashPath(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashPath = value }
}

func WithSUBClashAutoDetect(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashAutoDetect = value }
}

func WithSUBClashUserAgentRegex(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashUserAgentRegex = value }
}

func WithSUBJsonAutoDetect(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonAutoDetect = value }
}

func WithSUBJsonUserAgentRegex(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonUserAgentRegex = value }
}

func WithSUBJsonAlwaysArray(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonAlwaysArray = value }
}

func WithSUBJsonEnabled(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonEnabled = value }
}

func WithSUBClashEnabled(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashEnabled = value }
}

func WithSUBEncryption(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subEncrypt = value }
}

func WithSUBRemarkTemplate(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.remarkTemplate = value }
}

func WithSUBUpdateInterval(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.updateInterval = value }
}

func WithSUBJsonMux(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonMux = value }
}

func WithSUBJsonRules(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonRules = value }
}

func WithSUBJsonRoutingRules(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonRoutingRules = value }
}

func WithSUBJsonDns(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonDns = value }
}

func WithSUBJsonFinalMask(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonFinalMask = value }
}

func WithSUBJsonObservatory(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subJsonObservatory = value }
}

func WithSUBClashEnableRouting(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashEnableRouting = value }
}

func WithSUBClashRules(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashRules = value }
}

func WithSUBTitle(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subTitle = value }
}

func WithSUBSupportURL(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subSupportURL = value }
}

func WithSUBProfileURL(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subProfileURL = value }
}

func WithSUBProfileMode(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subProfileMode = value }
}

func WithSUBAnnounce(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subAnnounce = value }
}

func WithSUBEnableRouting(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subEnableRouting = value }
}

func WithSUBRoutingRules(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subRoutingRules = value }
}

func WithSUBHideSettings(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subHideSettings = value }
}

func WithSUBIncyEnableRouting(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subIncyEnableRouting = value }
}

func WithSUBIncyRoutingRules(value string) SUBControllerOption {
	return func(config *subControllerConfig) { config.subIncyRoutingRules = value }
}

func WithSUBHappConfig(value HappConfig) SUBControllerOption {
	return func(config *subControllerConfig) { config.happConfig = value }
}

func defaultSUBControllerConfig() subControllerConfig {
	return subControllerConfig{
		subFormatMode:    "both",
		subDefaultFormat: "auto",
		subPath:          "/sub/",
		subJsonPath:      "/json/",
		subClashPath:     "/clash/",
		subEncrypt:       true,
		remarkTemplate:   service.DefaultRemarkTemplate,
		updateInterval:   "12",
		subProfileMode:   service.SubProfileModeNone,
	}
}

// NewSUBController creates a new subscription controller with the given configuration.
func NewSUBController(g *gin.RouterGroup, options ...SUBControllerOption) *SUBController {
	config := defaultSUBControllerConfig()
	for _, option := range options {
		option(&config)
	}

	sub := NewSubService(config.remarkTemplate)
	releaseSettingsCache := sub.enableSettingsCache()
	subJsonSvc := NewSubJsonService(config.subJsonMux, config.subJsonRules, config.subJsonFinalMask, config.subJsonRoutingRules, sub)
	subJsonSvc.SetObservatoryConfig(config.subJsonObservatory)
	subJsonSvc.SetDnsConfig(config.subJsonDns)
	a := &SUBController{
		liveFormats:         config.liveFormats,
		subFormatMode:       config.subFormatMode,
		subDefaultFormat:    config.subDefaultFormat,
		subTitle:            config.subTitle,
		subSupportUrl:       config.subSupportURL,
		subProfileMode:      config.subProfileMode,
		subProfileUrl:       config.subProfileURL,
		subAnnounce:         config.subAnnounce,
		subEnableRouting:    config.subEnableRouting,
		subRoutingRules:     config.subRoutingRules,
		subJsonRoutingRules: config.subJsonRoutingRules,
		subHideSettings:     config.subHideSettings,
		happConfig:          config.happConfig,

		subIncyEnableRouting: config.subIncyEnableRouting,
		subIncyRoutingRules:  config.subIncyRoutingRules,

		subPath:            config.subPath,
		subJsonPath:        config.subJsonPath,
		subClashPath:       config.subClashPath,
		subClashAutoDetect: config.subClashAutoDetect,
		clashUserAgent:     compileUserAgentRegex("Clash/Mihomo", config.subClashUserAgentRegex, service.DefaultSubClashUserAgentRegex),
		jsonAutoDetect:     config.subJsonAutoDetect,
		jsonUserAgent:      compileUserAgentRegex("Xray JSON", config.subJsonUserAgentRegex, service.DefaultSubJsonUserAgentRegex),
		jsonAlwaysArray:    config.subJsonAlwaysArray,
		jsonEnabled:        config.subJsonEnabled,
		clashEnabled:       config.subClashEnabled,
		subEncrypt:         config.subEncrypt,
		updateInterval:     config.updateInterval,

		subService:      sub,
		subJsonService:  subJsonSvc,
		subClashService: NewSubClashService(config.subClashEnableRouting, config.subClashRules, sub, config.subClashRemoteDNS),

		subTemplateCache:     map[string]*cachedSubTemplate{},
		releaseSettingsCache: releaseSettingsCache,
	}
	a.initRouter(g)
	return a
}

// initRouter registers HTTP routes for subscription links and JSON endpoints
// on the provided router group.
func (a *SUBController) initRouter(g *gin.RouterGroup) {
	g.Use(a.loadSubscriptionFormats)
	gLink := g.Group(a.subPath, setNoCacheHeaders)
	gLink.GET(":subid", a.subs)
	gLink.HEAD(":subid", a.subs)
	gLink.GET(":subid/hwid-status", a.hwidStatus)
	gLink.HEAD(":subid/hwid-status", a.hwidStatus)
	if a.jsonEnabled {
		gJson := g.Group(a.subJsonPath, setNoCacheHeaders)
		gJson.GET(":subid", a.subJsons)
		gJson.HEAD(":subid", a.subJsons)
	}
	if a.clashEnabled {
		gClash := g.Group(a.subClashPath, setNoCacheHeaders)
		gClash.GET(":subid", a.subClashs)
		gClash.HEAD(":subid", a.subClashs)
		if sameSubscriptionPath(a.subClashPath, subMihomoPath) {
			// The configured Clash path already provides the full Mihomo profile.
		} else if owner := a.configuredSubscriptionPathOwner(subMihomoPath); owner != "" {
			logger.Warningf("Mihomo subscription alias %q is unavailable because it conflicts with the configured %s path", subMihomoPath, owner)
		} else {
			gMihomo := g.Group(subMihomoPath, setNoCacheHeaders)
			gMihomo.GET(":subid", a.subClashs)
			gMihomo.HEAD(":subid", a.subClashs)
		}
		if owner := a.configuredSubscriptionPathOwner(subClashLegacyPath); owner != "" {
			logger.Warningf("Legacy Clash subscription alias %q is unavailable because it conflicts with the configured %s path", subClashLegacyPath, owner)
		} else {
			gLegacy := g.Group(subClashLegacyPath, setNoCacheHeaders)
			gLegacy.GET(":subid", a.subClashLegacy)
			gLegacy.HEAD(":subid", a.subClashLegacy)
		}
	}
}

func sameSubscriptionPath(left, right string) bool {
	return strings.Trim(left, "/") == strings.Trim(right, "/")
}

func (a *SUBController) configuredSubscriptionPathOwner(candidate string) string {
	if sameSubscriptionPath(candidate, a.subPath) {
		return "raw subscription"
	}
	if a.jsonEnabled && sameSubscriptionPath(candidate, a.subJsonPath) {
		return "JSON subscription"
	}
	if a.clashEnabled && sameSubscriptionPath(candidate, a.subClashPath) {
		return "Clash subscription"
	}
	return ""
}

// maybeServeSubPage renders the HTML info page when the request comes from a
// browser (Accept: text/html) or explicitly asks for it (?html=1 or ?view=html).
// It reports whether the request was handled. The remark template's per-client
// info is for the content a client app imports — the raw subscription body. A
// browser viewing the HTML info page gets clean, name-only remarks (usage is
// shown in the page summary).
func (a *SUBController) maybeServeSubPage(c *gin.Context) bool {
	if strings.EqualFold(c.Query("view"), "raw") {
		return false
	}
	accept := c.GetHeader("Accept")
	explicitHTML := c.Query("html") == "1" || strings.EqualFold(c.Query("view"), "html")
	isHiddify := strings.Contains(strings.ToLower(c.Request.UserAgent()), "hiddify")
	wantsHTML := explicitHTML || !isHiddify && strings.Contains(strings.ToLower(accept), "text/html")
	if !wantsHTML {
		return false
	}
	page, ok := a.buildSubPageWithProfileVisibility(c)
	if ok {
		a.serveSubPage(c, page.BasePath, page)
	}
	return true
}

func (a *SUBController) buildSubPageWithProfileVisibility(c *gin.Context) (PageData, bool) {
	page, ok := a.buildSubPageData(c)
	if !ok {
		return PageData{}, false
	}
	// HTML previews and in-page refreshes must never expose links protected
	// by the device limit, and must not consume a slot themselves.
	hwid, found, err := a.clientService.HwidSlotStatusForSubID(c.Param("subid"))
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return PageData{}, false
	}
	if !found || hwid.Active {
		page.Result = []string{}
		page.Emails = []string{}
		page.TelegramRemarks = nil
		page.ClientFiles = nil
		page.NodeMs = nil
		page.ClientRoutes = nil
	}
	return page, true
}

func (a *SUBController) maybeServePageRequest(c *gin.Context) bool {
	// Same-origin HTTP timing. No profile generation, outbound dial or device registration.
	if strings.EqualFold(c.Query("format"), "ping") {
		setNoCacheHeaders(c)
		c.Status(http.StatusNoContent)
		return true
	}
	if !strings.EqualFold(c.Query("format"), "page-links") {
		return false
	}
	setNoCacheHeaders(c)
	if page, ok := a.buildSubPageWithProfileVisibility(c); ok {
		data := gin.H{
			"links": page.Result, "telegramRemarks": page.TelegramRemarks,
			"clientFiles": page.ClientFiles,
			"subUrl":      page.SubUrl, "subJsonUrl": page.SubJsonUrl, "subClashUrl": page.SubClashUrl,
			"subFormatMode": page.SubFormatMode,
		}
		page.addPingData(data)
		c.JSON(http.StatusOK, data)
	}
	return true
}

// Keep the initial page and its periodic refresh in sync, without adding
// probe details to the separate subscription information API.
func (page *PageData) addPingData(data map[string]any) {
	data["subPingMode"] = page.SubPingMode
	data["subPing"] = page.SubPing
	if len(page.ClientRoutes) > 0 {
		data["clientRoutes"] = page.ClientRoutes
	}
	if len(page.NodeMs) > 0 {
		data["nodeMs"] = page.NodeMs
	}
}

func (a *SUBController) maybeServeSubInfo(c *gin.Context) bool {
	if !strings.EqualFold(c.Query("format"), "info") {
		return false
	}
	page, ok := a.buildSubPageData(c)
	if !ok {
		return true
	}
	info := a.subPageContext(page)
	delete(info, "links")
	info["emails"] = dedupeEmails(page.Emails)
	c.JSON(http.StatusOK, info)
	return true
}

func (a *SUBController) buildSubPageData(c *gin.Context) (PageData, bool) {
	subId := c.Param("subid")
	_, host, _, hostHeader := a.subService.ResolveRequest(c)
	subReq := a.subService.ForRequest(host)
	subReq.subscriptionBody = false
	telegramRemarks := make(map[string]string)
	ping := a.settingService.GetSubscriptionPing()
	profiles := &pageProfiles{
		renderer: a.subJsonService, singBox: a.formatAllowed(c, "sing-box"), xray: a.formatAllowed(c, "xray"),
		ping: &ping,
	}
	subs, emails, lastOnline, traffic, err := subReq.collectSubscription(subId, telegramRemarks, profiles)
	if err != nil || (subs == nil && len(profiles.files) == 0 && !a.subscriptionFeatures(c).masque) {
		writeSubError(c, err)
		return PageData{}, false
	}
	// MASQUE has no raw share URI; keep its subscription page accessible even
	// when it is the subscriber's only enabled inbound.
	if subs == nil {
		subs = []string{}
	}
	subURL, subJsonURL, subClashURL := subReq.BuildURLs(a.subPath, a.subJsonPath, a.subClashPath, subId)
	if legacyBase, err := a.settingService.HiddifySubscriptionBase(subId); err != nil {
		writeSubError(c, err)
		return PageData{}, false
	} else if legacyBase != "" {
		subURL = strings.TrimRight(legacyBase, "/") + "/" + subId + "/"
	}
	if !a.jsonEnabled {
		subJsonURL = ""
	}
	if !a.clashEnabled {
		subClashURL = ""
	}
	basePath, exists := c.Get("base_path")
	if !exists {
		basePath = "/"
	}
	basePathStr := basePath.(string)
	metadata := a.metadataForSubRequest(func() *SubService { return subReq }, subId, "")
	page := subReq.BuildPageData(subId, hostHeader, traffic, lastOnline, subs, emails, subURL, subJsonURL, subClashURL, basePathStr, metadata.Title, metadata.SupportURL)
	page.SubAnnounce = metadata.Announce
	page.SubPingMode = ping.Mode
	page.SubPing = ping
	page.ClientFiles = profiles.files
	if ping.Browser() && len(profiles.routes) > 0 {
		page.ClientRoutes = make([]*service.ClientPingRoute, len(page.Result))
		for i, link := range page.Result {
			page.ClientRoutes[i] = profiles.routes[generatedLinkIdentity(link)]
		}
	}
	if len(profiles.latency) > 0 {
		page.NodeMs = make([]int, len(page.Result))
		for i, link := range page.Result {
			page.NodeMs[i] = profiles.latency[generatedLinkIdentity(link)]
		}
	}
	for _, link := range page.Result {
		if name := telegramRemarks[link]; name != "" {
			if page.TelegramRemarks == nil {
				page.TelegramRemarks = make(map[string]string)
			}
			page.TelegramRemarks[link] = name
		}
	}
	page.SubFormatMode = a.formatMode(c)
	if a.formatAllowed(c, "xray") {
		jsonURL := subJsonURL
		if jsonURL == "" {
			jsonURL = subURL
		}
		page.SubJsonUrl = appendSubscriptionFormat(jsonURL, "xray")
	} else {
		page.SubJsonUrl = ""
	}
	return page, true
}

func dedupeEmails(emails []string) []string {
	out := make([]string, 0, len(emails))
	seen := make(map[string]struct{}, len(emails))
	for _, email := range emails {
		if email == "" {
			continue
		}
		if _, dup := seen[email]; dup {
			continue
		}
		seen[email] = struct{}{}
		out = append(out, email)
	}
	return out
}

func buildRawSubscriptionBody(subs []string) string {
	var result strings.Builder
	for _, link := range normalizeGeneratedLinks(subs) {
		if coremodel.IsTelegramProxyLink(link) {
			continue
		}
		result.WriteString(link)
		result.WriteByte('\n')
	}
	return result.String()
}

// subs handles HTTP requests for subscription links, returning either HTML page or base64-encoded subscription data.
func (a *SUBController) subs(c *gin.Context) {
	userAgent := c.GetHeader("User-Agent")
	isHiddify := strings.Contains(strings.ToLower(userAgent), "hiddify")
	// Fetch page extras through the URL that actually served the page. This
	// also works for migrated Hiddify aliases and reverse proxies whose public
	// port differs from the subscription listener.
	if strings.EqualFold(c.Query("format"), "telemt") {
		serveTelemtSubscription(c)
		return
	}
	if a.maybeServePageRequest(c) {
		return
	}
	if a.maybeServeSubInfo(c) {
		logSubscriptionRoute(userAgent, "info")
		return
	}
	// Explicit native formats must take precedence over both HTML Accept
	// headers and app-specific User-Agent guessing. This also makes the links
	// on the subscription page directly inspectable in a browser.
	format := subscriptionFormat(c)
	if format == "sing-box" || format == "hiddify" || format == "xray" {
		if !a.enforceHwid(c) {
			return
		}
		if !a.serveJsonBody(c, a.jsonAlwaysArray, "application/json; charset=utf-8", strings.EqualFold(c.Query("view"), "raw"), format != "xray") {
			if !a.formatAllowed(c, "links") {
				writeSubError(c, nil)
			} else {
				logSubscriptionRoute(userAgent, "native-fallback-raw")
				a.serveRawSubscription(c)
			}
			return
		}
		a.recordSubscriptionFetch(c)
		logSubscriptionRoute(userAgent, format+"-json")
		return
	}
	if (format == "" || format == "all" && a.formatAllowed(c, "links")) && a.maybeServeSubPage(c) {
		logSubscriptionRoute(userAgent, "html")
		return
	}
	if !a.enforceHwid(c) {
		return
	}
	// A known Hiddify client can import these profiles even when the default
	// for unknown clients is raw links or Xray JSON.
	if format == "" && a.formatAllowed(c, "sing-box") &&
		isHiddify && a.subscriptionFeatures(c).hiddifyNative &&
		a.serveJsonBody(c, true, "application/json; charset=utf-8", false, true) {
		a.recordSubscriptionFetch(c)
		logSubscriptionRoute(userAgent, "hiddify-native-sing-box")
		return
	}
	// MASQUE has no portable URI scheme. Serve the whole selected subscription
	// as native JSON by default so unknown User-Agents do not silently lose it.
	// The all-links export can still carry URI-only siblings when no native
	// format represents the entire set.
	if (format == "" || format == "all") && a.subscriptionFeatures(c).masque {
		if a.serveJsonBody(c, a.jsonAlwaysArray, "application/json; charset=utf-8", false, true) {
			a.recordSubscriptionFetch(c)
			logSubscriptionRoute(userAgent, "masque-native-sing-box")
		} else if format == "all" && a.formatAllowed(c, "links") {
			a.serveRawSubscription(c)
		} else {
			writeMASQUEFormatError(c)
		}
		return
	}
	// Hiddify reads the same compatible links as the full export. Avoid
	// auto-detected Clash or native JSON for ordinary URI-capable profiles.
	if format == "" && isHiddify && a.formatAllowed(c, "links") {
		logSubscriptionRoute(userAgent, "hiddify-compatible-links")
		a.serveRawSubscription(c)
		return
	}
	if format == "" {
		format = a.defaultBodyFormat(c)
		c.Set("subscriptionFormat", format)
	}
	if format == "xray" || format == "sing-box" {
		if !a.serveJsonBody(c, a.jsonAlwaysArray, "application/json; charset=utf-8", strings.EqualFold(c.Query("view"), "raw"), format == "sing-box") {
			if !a.formatAllowed(c, "links") {
				writeSubError(c, nil)
			} else {
				logSubscriptionRoute(userAgent, "native-fallback-raw")
				a.serveRawSubscription(c)
			}
			return
		}
		a.recordSubscriptionFetch(c)
		return
	}
	if format != "standalone" && !a.formatAllowed(c, "links") {
		c.Status(http.StatusNotFound)
		return
	}
	if format != "links" && format != "all" && format != "standalone" {
		// MASQUE endpoints and ShadowTLS detours require native JSON for sing-box clients.
		if wantsNativeSingBox(userAgent) && a.subscriptionFeatures(c).nativeSingBox && a.serveJsonBody(c, true, "application/json; charset=utf-8", false, true) {
			a.recordSubscriptionFetch(c)
			logSubscriptionRoute(userAgent, "native-sing-box")
			return
		}
		if shouldAutoServeFormat(a.subClashAutoDetect, a.clashEnabled, false, userAgent, a.clashUserAgent) && a.serveClashBody(c, false, false, true) {
			a.recordSubscriptionFetch(c)
			logSubscriptionRoute(userAgent, "clash")
			return
		}
		if shouldAutoServeFormat(a.jsonAutoDetect, a.jsonEnabled, false, userAgent, a.jsonUserAgent) && a.serveJsonBody(c, true, "application/json; charset=utf-8", false, false) {
			a.recordSubscriptionFetch(c)
			logSubscriptionRoute(userAgent, "json")
			return
		}
	}
	logSubscriptionRoute(userAgent, "raw")
	a.serveRawSubscription(c)
}

// serveRawSubscription serves the compatible link feed or an explicitly
// selected export. The caller already checked device and format access.
func (a *SUBController) serveRawSubscription(c *gin.Context) {
	userAgent := c.GetHeader("User-Agent")
	subId := c.Param("subid")
	format := subscriptionFormat(c)
	if format != "standalone" && format != "all" && a.subscriptionFeatures(c).masque {
		writeMASQUEFormatError(c)
		return
	}
	scheme, host, hostWithPort, _ := a.subService.ResolveRequest(c)
	subReq := a.subService.ForRequest(host)
	subReq.subscriptionBody = true
	subReq.hiddifyLinks = format == "" && strings.Contains(strings.ToLower(userAgent), "hiddify")
	subs, _, _, traffic, err := subReq.getSubs(subId)
	if err != nil || subs == nil {
		writeSubError(c, err)
	} else {
		switch format {
		case "all":
			// Keep every VPN URI, including those requiring a dedicated client.
		case "standalone":
			subs = standaloneSubscriptionLinks(subs)
		default:
			subs = coreSubscriptionLinks(subs, subReq.hiddifyLinks)
		}
		result := buildRawSubscriptionBody(subs)

		// Add headers
		header := subReq.subscriptionUserinfo(traffic)
		metadata := a.metadataForSubRequest(func() *SubService { return subReq }, subId, builtinProfileURL(c, scheme, hostWithPort))
		a.ApplyCommonHeaders(c, header, a.updateInterval, metadata.Title, metadata.SupportURL, metadata.ProfileURL, metadata.Announce, a.subEnableRouting, a.subRoutingRules, a.subHideSettings)

		// Incy's profile rides the raw body; other clients must not see that line (#6062).
		if format != "standalone" && IsIncyClient(userAgent) && a.subIncyEnableRouting && a.subIncyRoutingRules != "" {
			incyRules, _, err := resolveIncyRoutingSource(a.subIncyRoutingRules)
			if err == nil && strings.TrimSpace(incyRules) != "" {
				result += incyRules + "\n"
				// INCY prioritizes the Routing header over its own body profile.
				c.Writer.Header().Del("Routing")
			}
		}

		if a.subEncrypt {
			c.String(200, base64.StdEncoding.EncodeToString([]byte(result)))
		} else {
			c.String(200, result)
		}
		a.recordSubscriptionFetch(c)
	}
}

func wantsNativeSingBox(agent string) bool {
	agent = strings.ToLower(agent)
	for _, name := range []string{"sing-box", "singbox", "nekobox", "nekoray"} {
		if strings.Contains(agent, name) {
			return true
		}
	}
	return false
}

type subscriptionFeatures struct {
	masque        bool
	hiddifyNative bool
	nativeSingBox bool
}

const subscriptionFeaturesKey = "subscriptionFeatures"

// Keep capability detection request-local: format negotiation and its fallback
// paths must not repeatedly load the same subscriber assignments and settings.
func (a *SUBController) subscriptionFeatures(c *gin.Context) subscriptionFeatures {
	if cached, ok := c.Get(subscriptionFeaturesKey); ok {
		if features, ok := cached.(subscriptionFeatures); ok {
			return features
		}
	}
	features := a.loadSubscriptionFeatures(c.Param("subid"))
	c.Set(subscriptionFeaturesKey, features)
	return features
}

func (a *SUBController) loadSubscriptionFeatures(subID string) subscriptionFeatures {
	req := a.subService.ForRequest("")
	inbounds, err := req.loadInboundsBySubId(subID)
	if err != nil {
		return subscriptionFeatures{}
	}
	if err := req.loadSubscriptionClients(inbounds, subID); err != nil {
		return subscriptionFeatures{}
	}
	return inspectSubscriptionFeatures(inbounds, func(inbound *model.Inbound) []model.Client {
		return req.matchingClients(inbound, subID)
	})
}

func inspectSubscriptionFeatures(inbounds []*model.Inbound, clientsFor func(*model.Inbound) []model.Client) subscriptionFeatures {
	var features subscriptionFeatures
	for _, inbound := range inbounds {
		if inbound == nil {
			continue
		}
		masque := inbound.Protocol == model.MASQUE
		nativeTLS := containsNativeTLSSubscription([]*model.Inbound{inbound})
		features.nativeSingBox = features.nativeSingBox || masque || nativeTLS
		if !masque && inbound.Protocol != model.WireGuard && !nativeTLS && !usesXDriveTransport(inbound) {
			continue
		}
		if features.hiddifyNative && (!masque || features.masque) {
			continue
		}
		for _, client := range clientsFor(inbound) {
			if client.Enable {
				features.hiddifyNative = true
				features.masque = features.masque || masque
				break
			}
		}
	}
	return features
}

func writeMASQUEFormatError(c *gin.Context) {
	c.String(http.StatusNotAcceptable, "MASQUE requires a native sing-box subscription; use ?format=sing-box or ?format=hiddify. Raw links, Xray and Clash cannot encode masque-client.")
}

func (a *SUBController) recordSubscriptionFetch(c *gin.Context) {
	if c.Request == nil || c.Request.Method != http.MethodGet || c.Writer.Status() != http.StatusOK {
		return
	}
	if err := a.subService.RecordSubscriptionFetch(c.Param("subid")); err != nil {
		logger.Warning("Failed to record subscription fetch:", err)
	}
}

func shouldAutoServeFormat(autoDetect, formatEnabled, wantsHTML bool, userAgent string, userAgentRegex *regexp.Regexp) bool {
	if !autoDetect || !formatEnabled || wantsHTML || userAgentRegex == nil {
		return false
	}
	return userAgentRegex.MatchString(userAgent)
}

func logSubscriptionRoute(userAgent, branch string) {
	logger.Debugf("Subscription request routed: branch=%s user_agent=%q", branch, sanitizeUserAgentForLog(userAgent))
}

func sanitizeUserAgentForLog(userAgent string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, userAgent)
	runes := []rune(clean)
	if len(runes) > 512 {
		return string(runes[:512])
	}
	return clean
}

func compileUserAgentRegex(name, pattern, defaultPattern string) *regexp.Regexp {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		pattern = strings.TrimSpace(defaultPattern)
	}
	if pattern == "" {
		return nil
	}
	compiled, err := regexp.Compile(pattern)
	if err == nil {
		return compiled
	}
	logger.Warningf("Invalid %s User-Agent regex %q; falling back to default %q: %v", name, pattern, defaultPattern, err)
	if strings.TrimSpace(defaultPattern) == "" {
		return nil
	}
	return regexp.MustCompile(defaultPattern)
}

// serveSubPage renders internal/web/dist/subpage.html for the current subscription
// request. The Vite-built SPA reads window.__SUB_PAGE_DATA__ on mount —
// we inject that here, along with window.X_UI_BASE_PATH so the
// page's static asset references resolve correctly when the panel runs
// behind a URL prefix.
func (a *SUBController) serveSubPage(c *gin.Context, basePath string, page PageData) {
	var body []byte
	if diskBody, diskErr := os.ReadFile("internal/web/dist/subpage.html"); diskErr == nil {
		body = diskBody
	} else {
		readBody, err := fs.ReadFile(distFS, "dist/subpage.html")
		if err != nil {
			c.String(http.StatusInternalServerError, "missing embedded subpage")
			return
		}
		body = readBody
	}

	// Vite emits absolute asset URLs (`/assets/...`); when the panel is
	// installed under a custom URL prefix, rewrite them so the bundle
	// loads from `<basePath>assets/...` where the static handler is
	// actually mounted.
	if basePath != "/" && basePath != "" {
		body = bytes.ReplaceAll(body, []byte(`src="/assets/`), []byte(`src="`+basePath+`assets/`))
		body = bytes.ReplaceAll(body, []byte(`href="/assets/`), []byte(`href="`+basePath+`assets/`))
	}

	subData := a.subPageContext(page)
	if len(page.ClientFiles) > 0 {
		subData["clientFiles"] = page.ClientFiles
	}
	page.addPingData(subData)
	if len(page.TelegramRemarks) != 0 {
		subData["telegramRemarks"] = page.TelegramRemarks
	}
	appearance, err := a.settingService.GetSubscriptionAppearance()
	if err == nil {
		subData["appearance"] = appearance
	}

	// When an admin has configured a custom subscription theme, render it
	// instead of the default SPA. We render into a buffer first so a template
	// that fails mid-execution can't leave a partially-written (corrupt)
	// response — on any error we log and fall through to the default page.
	if themeDir, _ := a.settingService.GetSubThemeDir(); themeDir != "" {
		if tmpl, err := a.loadSubTemplate(themeDir); err != nil {
			logger.Error("sub: custom template parse failed, using default page:", err)
		} else if tmpl == nil {
			logger.Warning("sub: subThemeDir set but no usable template found, using default page:", themeDir)
		} else {
			var buf bytes.Buffer
			if execErr := tmpl.Execute(&buf, subData); execErr != nil {
				logger.Error("sub: custom template execution failed, using default page:", execErr)
			} else {
				c.Data(http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
				return
			}
		}
	}

	subDataJSON, err := json.Marshal(subData)
	if err != nil {
		subDataJSON = []byte("{}")
	}

	// Defense-in-depth string-escape for the basePath embed — admin-
	// controlled but cheap to harden.
	jsEscape := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\r", `\r`,
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
	)
	escapedBase := jsEscape.Replace(basePath)

	inject := []byte(`<script>window.X_UI_BASE_PATH="` + escapedBase + `";` +
		`window.__SUB_PAGE_DATA__=` + string(subDataJSON) + `;</script></head>`)
	out := bytes.Replace(body, []byte("</head>"), inject, 1)

	c.Data(http.StatusOK, "text/html; charset=utf-8", out)
}

// subPageContext builds the shared view-model map: the template context for
// custom sub themes, the window.__SUB_PAGE_DATA__ payload the SPA reads, and
// (without links) the ?format=info JSON body. The panel's "Calendar Type"
// setting decides whether dates render Gregorian or Jalali — surfaced here so
// consumers match the rest of the panel without a round-trip.
func (a *SUBController) subPageContext(page PageData) map[string]any {
	datepicker, _ := a.settingService.GetDatepicker()
	if datepicker == "" {
		datepicker = "gregorian"
	}
	subUpdates, _ := a.settingService.GetSubUpdates()
	updateHours, _ := strconv.Atoi(subUpdates)

	return map[string]any{
		"sId":           page.SId,
		"enabled":       page.Enabled,
		"isOnline":      page.IsOnline,
		"download":      page.Download,
		"upload":        page.Upload,
		"total":         page.Total,
		"used":          page.Used,
		"remained":      page.Remained,
		"expire":        page.Expire,
		"lastOnline":    page.LastOnline,
		"downloadByte":  page.DownloadByte,
		"uploadByte":    page.UploadByte,
		"totalByte":     page.TotalByte,
		"subUrl":        page.SubUrl,
		"subJsonUrl":    page.SubJsonUrl,
		"subFormatMode": page.SubFormatMode,
		"subClashUrl":   page.SubClashUrl,
		"subTitle":      page.SubTitle,
		"subSupportUrl": page.SubSupportUrl,
		"subUpdates":    updateHours,
		"links":         page.Result,
		"emails":        page.Emails,
		"datepicker":    datepicker,
		"announce":      page.SubAnnounce,
	}
}

func (a *SUBController) enforceHwid(c *gin.Context) bool {
	allowed, err := a.clientService.CheckSubscriptionDevice(c.Writer, c.Request, c.Param("subid"))
	if err != nil {
		writeSubError(c, err)
		return false
	}
	if !allowed {
		c.Status(http.StatusNotFound)
	}
	return allowed
}

// hwidStatus serves read-only device-slot counters for a subscription. It
// deliberately skips enforceHwid: asking about slots must not consume one.
func (a *SUBController) hwidStatus(c *gin.Context) {
	status, found, err := a.clientService.HwidSlotStatusForSubID(c.Param("subid"))
	if err != nil || !found {
		writeSubError(c, err)
		return
	}
	c.JSON(http.StatusOK, status)
}

// setNoCacheHeaders runs on every subscription route group: each one serves a per-subscriber body
// with live traffic, expiry and routing headers that no cache may keep.
func setNoCacheHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
}

// loadSubTemplate returns the parsed custom subscription template located in
// themeDir, preferring sub.html over index.html. Parsed templates are cached and
// only re-parsed when the underlying file's modification time changes, so admin
// edits are picked up without paying a disk read + HTML parse on every request.
//
// It returns (nil, nil) when themeDir is not a usable directory or contains no
// template file — the caller should fall back to the default page. A non-nil
// error means a template file exists but failed to parse.
func (a *SUBController) loadSubTemplate(themeDir string) (*template.Template, error) {
	info, err := os.Stat(themeDir)
	if err != nil || !info.IsDir() {
		return nil, nil
	}

	templatePath := filepath.Join(themeDir, "index.html")
	if _, err := os.Stat(filepath.Join(themeDir, "sub.html")); err == nil {
		templatePath = filepath.Join(themeDir, "sub.html")
	}

	fi, err := os.Stat(templatePath)
	if err != nil {
		return nil, nil
	}
	modTime := fi.ModTime()

	a.subTemplateMu.RLock()
	cached := a.subTemplateCache[templatePath]
	a.subTemplateMu.RUnlock()
	if cached != nil && cached.modTime.Equal(modTime) {
		return cached.tmpl, nil
	}

	tmpl, err := template.ParseFiles(templatePath)
	if err != nil {
		return nil, err
	}

	a.subTemplateMu.Lock()
	// Only the active custom theme path is useful at a time. Drop stale
	// paths so repeated theme-directory changes cannot accumulate parsed
	// templates for old locations.
	for cachedPath := range a.subTemplateCache {
		if cachedPath != templatePath {
			delete(a.subTemplateCache, cachedPath)
		}
	}
	a.subTemplateCache[templatePath] = &cachedSubTemplate{tmpl: tmpl, modTime: modTime}
	a.subTemplateMu.Unlock()
	return tmpl, nil
}

// subJsons handles HTTP requests for JSON subscription configurations. The
// device limit is enforced on every body route, ?view=raw included (#GHSA-7ww3).
func (a *SUBController) subJsons(c *gin.Context) {
	if a.maybeServePageRequest(c) {
		return
	}
	format := subscriptionFormat(c)
	if format == "" && a.formatMode(c) != "both" && a.formatMode(c) != "" {
		format = a.defaultBodyFormat(c)
		c.Set("subscriptionFormat", format)
	}
	if format == "xray" || format == "sing-box" || format == "hiddify" || strings.EqualFold(c.Query("view"), "raw") {
		if !a.enforceHwid(c) {
			return
		}
		if !a.serveJsonBody(c, a.jsonAlwaysArray, "application/json; charset=utf-8", true, false) {
			writeSubError(c, nil)
		}
		a.recordSubscriptionFetch(c)
		return
	}
	if a.maybeServeSubPage(c) {
		return
	}
	if !a.enforceHwid(c) {
		return
	}
	a.serveJson(c, a.jsonAlwaysArray, "text/plain; charset=utf-8")
}

func (a *SUBController) serveJson(c *gin.Context, alwaysReturnArray bool, contentType string) {
	if !a.serveJsonBody(c, alwaysReturnArray, contentType, false, false) {
		writeSubError(c, nil)
	}
	a.recordSubscriptionFetch(c)
}

func (a *SUBController) serveJsonBody(c *gin.Context, alwaysReturnArray bool, contentType string, rawDownload, forceSingBox bool) bool {
	subId := c.Param("subid")
	scheme, host, hostWithPort, _ := a.subService.ResolveRequest(c)
	var jsonSub, header string
	var err error
	format := subscriptionFormat(c)
	isHiddify := strings.Contains(strings.ToLower(c.Request.UserAgent()), "hiddify")
	// Negotiate native Hiddify JSON for profiles that need it, including on
	// the legacy /json/ path. An explicit format can also select it without
	// relying on the importing app's User-Agent.
	native := forceSingBox || format == "sing-box" || format == "hiddify" || (format != "xray" && (isHiddify && a.subscriptionFeatures(c).hiddifyNative || wantsNativeSingBox(c.Request.UserAgent()) && a.subscriptionFeatures(c).nativeSingBox))
	if !native && a.subscriptionFeatures(c).masque {
		writeMASQUEFormatError(c)
		return true
	}
	if native && !a.formatAllowed(c, "sing-box") || !native && !a.formatAllowed(c, "xray") {
		return false
	}
	if format == "hiddify" || (isHiddify && native && format != "xray") {
		compatible := format != "all"
		jsonSub, header, err = a.subJsonService.getSingBoxJson(subId, host, false, true, compatible, compatible, format == "hiddify")
	} else if native {
		jsonSub, header, err = a.subJsonService.getSingBoxJson(subId, host, alwaysReturnArray, false, format == "sing-box", format != "all", false)
	} else {
		jsonSub, header, err = a.subJsonService.getJson(subId, host, alwaysReturnArray, format == "xray", true)
	}
	if err != nil {
		if errors.Is(err, errSubscriptionFormatUnsupported) {
			return false
		}
		writeSubError(c, err)
		return true
	}
	if len(jsonSub) == 0 && header == "" {
		return false
	}
	var subReq *SubService
	metadata := a.metadataForSubRequest(func() *SubService {
		if subReq == nil {
			subReq = a.subService.ForRequest(host)
		}
		return subReq
	}, subId, builtinProfileURL(c, scheme, hostWithPort))
	a.ApplyCommonHeaders(c, header, a.updateInterval, metadata.Title, metadata.SupportURL, metadata.ProfileURL, metadata.Announce, a.subEnableRouting, a.subRoutingRules, a.subHideSettings)
	if rawDownload {
		c.Writer.Header().Set("Content-Disposition", `attachment; filename="subscription.json"`)
	}

	c.Data(200, contentType, []byte(jsonSub))
	return true
}

func (a *SUBController) subClashs(c *gin.Context) {
	a.subClash(c, false)
}

func (a *SUBController) subClashLegacy(c *gin.Context) {
	a.subClash(c, true)
}

func (a *SUBController) subClash(c *gin.Context, legacy bool) {
	if a.maybeServePageRequest(c) {
		return
	}
	if strings.EqualFold(c.Query("view"), "raw") {
		if !a.enforceHwid(c) {
			return
		}
		if !a.serveClashBody(c, true, legacy, false) {
			writeSubError(c, nil)
		}
		a.recordSubscriptionFetch(c)
		return
	}
	if a.maybeServeSubPage(c) {
		return
	}
	if !a.enforceHwid(c) {
		return
	}
	if !a.serveClashBody(c, false, legacy, false) {
		writeSubError(c, nil)
	}
	a.recordSubscriptionFetch(c)
}

func (a *SUBController) serveClashBody(c *gin.Context, rawDownload, legacy, coreOnly bool) bool {
	subId := c.Param("subid")
	if a.subscriptionFeatures(c).masque {
		writeMASQUEFormatError(c)
		return true
	}
	scheme, host, hostWithPort, _ := a.subService.ResolveRequest(c)
	clashSub, header, err := a.subClashService.getClash(subId, host, legacy, coreOnly)
	if err != nil {
		if errors.Is(err, errSubscriptionFormatUnsupported) {
			return false
		}
		if errors.Is(err, errNoLegacyClashProxies) {
			c.String(http.StatusUnprocessableEntity, err.Error())
			return true
		}
		writeSubError(c, err)
		return true
	}
	if len(clashSub) == 0 && header == "" {
		return false
	}
	var subReq *SubService
	metadata := a.metadataForSubRequest(func() *SubService {
		if subReq == nil {
			subReq = a.subService.ForRequest(host)
		}
		return subReq
	}, subId, builtinProfileURL(c, scheme, hostWithPort))
	a.ApplyCommonHeaders(c, header, a.updateInterval, metadata.Title, metadata.SupportURL, metadata.ProfileURL, metadata.Announce, a.subEnableRouting, a.subRoutingRules, a.subHideSettings)
	if rawDownload {
		c.Writer.Header().Set("Content-Disposition", `attachment; filename="subscription.yaml"`)
	} else if metadata.Title != "" {
		// Clash clients commonly use Content-Disposition to choose the imported profile name.
		c.Writer.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename*=UTF-8''%s`, url.PathEscape(metadata.Title)))
	}
	c.Data(200, "application/yaml; charset=utf-8", []byte(clashSub))
	return true
}

func builtinProfileURL(c *gin.Context, scheme, hostWithPort string) string {
	// Drop download/format selectors so the opt-in link always opens the HTML page.
	return fmt.Sprintf("%s://%s%s?html=1", scheme, hostWithPort, c.Request.URL.EscapedPath())
}

// ApplyCommonHeaders sets common HTTP headers for subscription responses including user info, update interval, and profile title.
func (a *SUBController) ApplyCommonHeaders(
	c *gin.Context,
	header,
	updateInterval,
	profileTitle string,
	profileSupportUrl string,
	profileUrl string,
	profileAnnounce string,
	profileEnableRouting bool,
	profileRoutingRules string,
	profileHideSettings bool,
) {
	c.Writer.Header().Set("Subscription-Userinfo", header)
	c.Writer.Header().Set("Profile-Update-Interval", updateInterval)

	// Basics
	if profileTitle != "" {
		c.Writer.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(profileTitle)))
	}
	if profileSupportUrl != "" {
		c.Writer.Header().Set("Support-Url", profileSupportUrl)
	}
	if profileUrl != "" {
		c.Writer.Header().Set("Profile-Web-Page-Url", profileUrl)
	}
	if profileAnnounce != "" {
		c.Writer.Header().Set("Announce", "base64:"+base64.StdEncoding.EncodeToString([]byte(profileAnnounce)))
	}

	// The Happ tab is Happ-only, so INCY reads it as blank and gets the shared
	// JSON profile instead; INCY takes a routing link of any scheme (#6062).
	incyClient := c.Request != nil && IsIncyClient(c.GetHeader("User-Agent"))
	if incyClient {
		profileEnableRouting, profileRoutingRules = false, ""
	}
	rules, remote, routingErr := resolveRoutingSource(remoteRoutingHapp, profileRoutingRules)
	if strings.TrimSpace(profileRoutingRules) == "" {
		// Happ/INCY fetch the geo files the baked rules reference through this
		// header; unlike the documents, it keeps the profile's own DNS servers.
		rules, remote, routingErr = jsonRoutingHeaderSource(a.subJsonRoutingRules), false, nil
	}
	// The off values undo a previously pushed setting, so they ride the same
	// opt-in as every other Happ header rather than reaching every Happ client.
	happManaged := a.happConfig.AutoDetect && c.Request != nil && IsHappClient(c.GetHeader("User-Agent"))
	if profileEnableRouting {
		c.Writer.Header().Set("Routing-Enable", "true")
	} else if happManaged {
		c.Writer.Header().Set("Routing-Enable", "0")
	}
	if (routingErr == nil || !remote) && strings.TrimSpace(rules) != "" {
		c.Writer.Header().Set("Routing", rules)
	}
	if profileHideSettings {
		c.Writer.Header().Set("Hide-Settings", "1")
	} else if happManaged {
		c.Writer.Header().Set("Hide-Settings", "0")
	}

	ApplyHappHeaders(c, a.happConfig, happManaged)
}

func WithSUBClashRemoteDNS(value bool) SUBControllerOption {
	return func(config *subControllerConfig) { config.subClashRemoteDNS = value }
}

// Close unhooks the controller's settings cache from panel mutations.
func (a *SUBController) Close() {
	a.releaseSettingsCache()
}
