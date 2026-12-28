package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	vkCallsCookie       = "__Host-xui-vk-calls"
	vkCallsFlowSeconds  = 300
	vkCallsAuthorizeURL = "https://id.vk.ru/authorize"
	vkCallsTokenURL     = "https://id.vk.ru/oauth2/auth"
	vkCallsStartURL     = "https://api.vk.ru/method/calls.start"
)

var (
	vkCallsAppID  = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	vkCallsState  = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	vkCallsInvite = regexp.MustCompile(`^https://(?:(?:vk\.com|vk\.ru)/call|calls\.vk\.com)/join/[A-Za-z0-9_-]+/?(?:[?#][^[:space:]]*)?$`)
	vkCallsHTTP   = &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

type vkCallsConfig struct {
	appID       string
	redirectURI string
	origin      string
	scope       string
}

func configuredVKCalls(callbackPath string) vkCallsConfig {
	appID := strings.TrimSpace(os.Getenv("XUI_VKID_APP_ID"))
	redirectURI := strings.TrimSpace(os.Getenv("XUI_VKID_REDIRECT_URI"))
	parsed, err := url.Parse(redirectURI)
	if !vkCallsAppID.MatchString(appID) || err != nil || parsed.Scheme != "https" ||
		parsed.Hostname() == "" || parsed.User != nil || parsed.EscapedPath() != callbackPath ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return vkCallsConfig{}
	}
	return vkCallsConfig{
		appID: appID, redirectURI: redirectURI, origin: "https://" + parsed.Host,
		scope: strings.TrimSpace(os.Getenv("XUI_VKID_SCOPE")),
	}
}

func (a *ServerController) initVKCallsRouter(g *gin.RouterGroup) {
	vk := g.Group("/vk-turn-proxy/vk-auth")
	callbackPath := vk.BasePath() + "/callback"
	vk.GET("/config", func(c *gin.Context) {
		config := configuredVKCalls(callbackPath)
		c.Header("Cache-Control", "no-store")
		jsonObj(c, gin.H{"redirectUri": config.redirectURI}, nil)
	})
	vk.POST("/start", func(c *gin.Context) {
		startVKCallsAuth(c, configuredVKCalls(callbackPath))
	})
	vk.GET("/callback", func(c *gin.Context) {
		completeVKCallsAuth(c, configuredVKCalls(callbackPath))
	})
}

func startVKCallsAuth(c *gin.Context, config vkCallsConfig) {
	c.Header("Cache-Control", "no-store")
	// The panel CSRF middleware protects this POST. Browsers can serialize a
	// same-origin request's Origin as null under our no-referrer policy.
	origin := c.GetHeader("Origin")
	if config.appID == "" || (origin != "" && origin != "null" && origin != config.origin) {
		jsonObj(c, nil, errors.New("VK ID requires a matching HTTPS callback URL on this panel"))
		return
	}
	var randomBytes [64]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		jsonObj(c, nil, errors.New("could not initialize VK ID authorization"))
		return
	}
	state := base64.RawURLEncoding.EncodeToString(randomBytes[:32])
	verifier := base64.RawURLEncoding.EncodeToString(randomBytes[32:])
	challenge := sha256.Sum256([]byte(verifier))
	setVKCallsCookie(c, state, verifier, vkCallsFlowSeconds)
	query := url.Values{
		"client_id": {config.appID}, "redirect_uri": {config.redirectURI},
		"response_type": {"code"}, "state": {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	if config.scope != "" {
		query.Set("scope", config.scope)
	}
	jsonObj(c, gin.H{"url": vkCallsAuthorizeURL + "?" + query.Encode(), "state": state}, nil)
}

func setVKCallsCookie(c *gin.Context, state, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: vkCallsCookie + "-" + state, Value: value, Path: "/", MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func completeVKCallsAuth(c *gin.Context, config vkCallsConfig) {
	c.Header("Cache-Control", "no-store")
	state := c.Query("state")
	if config.appID == "" || !vkCallsState.MatchString(state) {
		c.String(http.StatusBadRequest, "VK ID: expired or invalid authorization. Return to the panel and try again.")
		return
	}
	verifier, _ := c.Cookie(vkCallsCookie + "-" + state)
	if !vkCallsState.MatchString(verifier) {
		c.String(http.StatusBadRequest, "VK ID: expired or invalid authorization. Return to the panel and try again.")
		return
	}
	setVKCallsCookie(c, state, "", -1)
	reply := gin.H{}
	code, device := c.Query("code"), c.Query("device_id")
	if c.Query("error") != "" || code == "" || len(code) > 2048 || device == "" || len(device) > 512 {
		reply["error"] = "denied"
	} else {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		invite, err := createVKCall(ctx, vkCallsHTTP, config, code, device, state, verifier)
		if err != nil {
			reply["error"] = err.Error()
		} else {
			reply["invite"] = invite
		}
	}
	message, _ := json.Marshal(reply)
	nonce := c.GetString("csp_nonce")
	// The popup and the panel share an origin after the callback. Only their
	// authorization channel receives the invitation; VK tokens stay server-side.
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(fmt.Sprintf(
		`<!doctype html><meta charset="utf-8"><title>VK ID</title><p>VK ID · Вернитесь в панель / Return to the panel.</p><script nonce="%s">
history.replaceState(null, "", location.pathname);
const channel = new BroadcastChannel("xui-vk-calls-" + "%s");
channel.postMessage(%s);
channel.close();
window.close();
</script>`, nonce, state, message)))
}

func createVKCall(ctx context.Context, client *http.Client, config vkCallsConfig, code, device, state, verifier string) (string, error) {
	var token struct {
		AccessToken string `json:"access_token"`
		State       string `json:"state"`
		Error       string `json:"error"`
	}
	err := postVKCallsForm(ctx, client, vkCallsTokenURL, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {config.appID},
		"redirect_uri": {config.redirectURI}, "code_verifier": {verifier},
		"device_id": {device}, "state": {state}, "code": {code},
	}, &token)
	if err != nil || token.Error != "" || token.AccessToken == "" || (token.State != "" && token.State != state) {
		return "", errors.New("authorization")
	}
	var result struct {
		Response struct {
			JoinLink string `json:"join_link"`
		} `json:"response"`
		Error struct {
			Code int `json:"error_code"`
		} `json:"error"`
	}
	err = postVKCallsForm(ctx, client, vkCallsStartURL, url.Values{
		"v": {"5.199"}, "access_token": {token.AccessToken},
	}, &result)
	if err != nil {
		return "", errors.New("unavailable")
	}
	if result.Error.Code != 0 {
		return "", fmt.Errorf("api:%d", result.Error.Code)
	}
	if invite := result.Response.JoinLink; len(invite) <= 2048 && vkCallsInvite.MatchString(invite) {
		return invite, nil
	}
	return "", errors.New("invite")
}

func postVKCallsForm(ctx context.Context, client *http.Client, endpoint string, form url.Values, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("VK returned HTTP %d", response.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(target)
}
