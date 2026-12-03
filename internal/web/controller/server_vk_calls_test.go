package controller

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type vkCallsTestTransport func(*http.Request) (*http.Response, error)

func (roundTrip vkCallsTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return roundTrip(req)
}

func TestVKCallsAuthorizationFlow(t *testing.T) {
	const origin = "https://panel.example"
	const base = "/secret/panel/api/server/vk-turn-proxy/vk-auth"
	const invite = "https://vk.com/call/join/test-invitation"
	t.Setenv("XUI_VKID_APP_ID", "123")
	t.Setenv("XUI_VKID_REDIRECT_URI", origin+base+"/callback")
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("csp_nonce", "test-nonce") })
	(&ServerController{}).initVKCallsRouter(router.Group("/secret/panel/api/server"))

	request := httptest.NewRequest(http.MethodPost, origin+base+"/start", nil)
	request.Header.Set("Origin", "null")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	var start struct {
		Success bool `json:"success"`
		Obj     struct {
			URL   string `json:"url"`
			State string `json:"state"`
		} `json:"obj"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &start); err != nil || !start.Success {
		t.Fatalf("authorization start: %v %s", err, recorder.Body)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure ||
		cookies[0].Path != "/" || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("wanted a single secure VK flow cookie")
	}
	verifier := cookies[0].Value
	authorize, err := url.Parse(start.Obj.URL)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(verifier))
	if authorize.Host != "id.vk.ru" || authorize.Query().Get("state") != start.Obj.State ||
		authorize.Query().Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatal("authorization URL did not use the generated state and PKCE verifier")
	}

	calls := 0
	original := vkCallsHTTP
	t.Cleanup(func() { vkCallsHTTP = original })
	vkCallsHTTP = &http.Client{Transport: vkCallsTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if err := req.ParseForm(); err != nil || req.Method != http.MethodPost || req.URL.RawQuery != "" {
			t.Fatalf("expected form-encoded POST: %v", err)
		}
		var body string
		switch req.URL.String() {
		case vkCallsTokenURL:
			if req.Form.Get("code_verifier") != verifier || req.Form.Get("code") != "test-code" || req.Form.Get("device_id") != "test-device" {
				t.Fatal("invalid code exchange request")
			}
			body = `{"access_token":"test-private-token"}`
		case vkCallsStartURL:
			if req.Form.Get("access_token") != "test-private-token" {
				t.Fatal("missing VK user token")
			}
			body = `{"response":{"join_link":"` + invite + `"}}`
		default:
			t.Fatalf("unexpected VK endpoint %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}

	for _, state := range []string{strings.Repeat("x", 43), start.Obj.State} {
		callback := httptest.NewRequest(http.MethodGet, origin+base+"/callback?code=test-code&device_id=test-device&state="+state, nil)
		callback.AddCookie(cookies[0])
		result := httptest.NewRecorder()
		router.ServeHTTP(result, callback)
		if state != start.Obj.State {
			if result.Code != http.StatusBadRequest || calls != 0 {
				t.Fatal("mismatched state must not contact VK")
			}
			continue
		}
		body := result.Body.String()
		if result.Code != http.StatusOK || calls != 2 || !strings.Contains(body, invite) ||
			!strings.Contains(body, `nonce="test-nonce"`) || strings.Contains(body, "test-private-token") {
			t.Fatal("callback should report only the invitation under the page's CSP")
		}
		if reset := result.Result().Cookies(); len(reset) != 1 || reset[0].MaxAge >= 0 {
			t.Fatal("completed state and PKCE verifier must be cleared")
		}
	}
}
