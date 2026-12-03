package domainfront

import (
	"bytes"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// RadioSite stores the settings for an operator-owned public radio page.
// The settings use the existing cover-site content field for node compatibility.
type RadioSite struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Stream      string `json:"stream"`
	Format      string `json:"format"`
	Theme       string `json:"theme"`
	Background  string `json:"background"`
	Foreground  string `json:"foreground"`
	Accent      string `json:"accent"`
	Card        string `json:"card"`
	MetaTitle   string `json:"metaTitle"`
	MetaDesc    string `json:"metaDesc"`
	Keywords    string `json:"keywords"`
}

var (
	radioHex    = regexp.MustCompile("^#[0-9a-fA-F]{6}$")
	radioThemes = map[string][4]string{
		"dark":   {"#101827", "#f1f5f9", "#38bdf8", "#182437"},
		"light":  {"#f1f5f9", "#172033", "#0369a1", "#ffffff"},
		"forest": {"#142b23", "#e7f5eb", "#78dba1", "#1e382e"},
		"ocean":  {"#103047", "#e0f2fe", "#67e8f9", "#163d55"},
		"sunset": {"#402339", "#fff1e6", "#fbbf77", "#503047"},
	}
)

var radioFormats = map[string]string{
	"auto": "", "mp3": "audio/mpeg", "aac": "audio/aac",
	"ogg": "audio/ogg", "hls": "application/vnd.apple.mpegurl",
}

func ParseRadioSite(raw string) (RadioSite, error) {
	var site RadioSite
	if len(raw) > 16384 || !utf8.ValidString(raw) {
		return site, errors.New("radio settings exceed the size limit or are not UTF-8")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&site); err != nil {
		return site, errors.New("invalid radio settings")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return site, errors.New("invalid trailing radio settings")
	}
	site.Name = strings.TrimSpace(site.Name)
	site.Stream = strings.TrimSpace(site.Stream)
	if site.Name == "" || utf8.RuneCountInString(site.Name) > 80 ||
		utf8.RuneCountInString(site.Description) > 300 ||
		utf8.RuneCountInString(site.MetaTitle) > 100 ||
		utf8.RuneCountInString(site.MetaDesc) > 300 ||
		utf8.RuneCountInString(site.Keywords) > 200 {
		return site, errors.New("radio name is required and text must fit the field limits")
	}
	for _, value := range []string{site.Name, site.Description, site.MetaTitle, site.MetaDesc, site.Keywords} {
		if strings.ContainsRune(value, 0) {
			return site, errors.New("radio text contains a NUL byte")
		}
	}
	u, err := url.Parse(site.Stream)
	if err != nil || len(site.Stream) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Contains(site.Stream, "#") || strings.ContainsAny(site.Stream, " \t\r\n\\") {
		return site, errors.New("radio requires a direct HTTPS audio URL without credentials or fragment")
	}
	if _, ok := radioFormats[site.Format]; !ok {
		return site, errors.New("unsupported radio stream format")
	}
	if colors, ok := radioThemes[site.Theme]; ok {
		site.Background, site.Foreground, site.Accent, site.Card = colors[0], colors[1], colors[2], colors[3]
	} else {
		// Previously stored settings did not expose a separate card color.
		if site.Card == "" {
			site.Card = site.Background
		}
		if site.Theme != "custom" || !radioHex.MatchString(site.Background) || !radioHex.MatchString(site.Foreground) || !radioHex.MatchString(site.Accent) || !radioHex.MatchString(site.Card) {
			return site, errors.New("invalid radio theme or colors")
		}
	}
	if strings.TrimSpace(site.MetaTitle) == "" {
		site.MetaTitle = site.Name
	}
	if strings.TrimSpace(site.MetaDesc) == "" {
		site.MetaDesc = site.Description
	}
	return site, nil
}

var radioPage = template.Must(template.New("radio").Parse(`<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.MetaTitle}}</title><meta name="description" content="{{.MetaDesc}}"><meta name="keywords" content="{{.Keywords}}">
<meta name="referrer" content="no-referrer"><meta http-equiv="Content-Security-Policy" content="media-src https:; object-src 'none'">
<style>
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:24px;background:{{.BG}};color:{{.FG}};font:16px/1.6 system-ui,sans-serif}
main{width:min(100%,560px);padding:clamp(24px,6vw,48px);border:1px solid currentColor;border-radius:26px;text-align:center;background:{{.CardColor}}}
.mark{display:grid;place-items:center;margin:0 auto 24px;width:80px;height:80px;border:2px solid {{.AC}};border-radius:24px;color:{{.AC}};font-size:38px}
h1{font-size:clamp(28px,6vw,44px);line-height:1.15;margin:12px 0;overflow-wrap:anywhere}p{overflow-wrap:anywhere}
.kicker{font-size:12px;letter-spacing:.18em;text-transform:uppercase;color:{{.AC}}}audio{display:block;width:100%;margin:28px 0 12px}small{opacity:.8}
</style></head><body><main><div class="mark" aria-hidden="true">♫</div><div class="kicker">Online radio · Прямой эфир</div>
<h1>{{.Name}}</h1><p>{{.Description}}</p><audio controls preload="none" aria-label="Радиоплеер"><source src="{{.Stream}}"{{if .MIME}} type="{{.MIME}}"{{end}}>Ваш браузер не поддерживает аудио.</audio>
<small>Нажмите воспроизведение, чтобы слушать эфир. / Press play to listen.</small></main></body></html>`))

// RenderRadioSite generates a static page, never fetching the stream server-side.
// CSS values are safe because ParseRadioSite accepts only validated hex colors.
func RenderRadioSite(raw string) (string, error) {
	site, err := ParseRadioSite(raw)
	if err != nil {
		return "", err
	}
	data := struct {
		RadioSite
		BG, FG, AC, CardColor template.CSS
		MIME                  string
	}{site, template.CSS(site.Background), template.CSS(site.Foreground), template.CSS(site.Accent), template.CSS(site.Card), radioFormats[site.Format]}
	var out bytes.Buffer
	if err := radioPage.Execute(&out, data); err != nil {
		return "", err
	}
	return out.String(), nil
}
