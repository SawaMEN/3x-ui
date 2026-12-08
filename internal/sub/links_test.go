package sub

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestSplitLinkLines(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"single_line", "vless://abc", []string{"vless://abc"}},
		{"two_lines", "vless://abc\nvmess://xyz", []string{"vless://abc", "vmess://xyz"}},
		{"trims_each_line", "  vless://abc  \n\tvmess://xyz\t", []string{"vless://abc", "vmess://xyz"}},
		{"skips_blank_lines", "vless://abc\n\n\nvmess://xyz\n", []string{"vless://abc", "vmess://xyz"}},
		{"deduplicates_exact_lines", "vless://abc\nvless://abc\nvmess://xyz", []string{"vless://abc", "vmess://xyz"}},
		{"prefers_simple_mieru_pair", "mieru://QUJDRA==\nmierus://user:pass@example.com?port=443&protocol=TCP#Mieru", []string{"mierus://user:pass@example.com?port=443&protocol=TCP#Mieru"}},
		{"keeps_native_mieru_when_alone", "mieru://QUJDRA==", []string{"mieru://QUJDRA=="}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := splitLinkLines(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("splitLinkLines(%q) = %#v, want %#v", c.in, got, c.want)
			}
		})
	}
}

func TestSplitLinkLines_PrefersNativeMieruWhenConfigured(t *testing.T) {
	seedSubDB(t)
	db := database.GetDB()
	ib := &model.Inbound{
		UserId:   1,
		Tag:      "mieru-native-format",
		Enable:   true,
		Listen:   "0.0.0.0",
		Port:     2012,
		Protocol: model.Mieru,
		Remark:   "Mieru native",
		Settings: `{"shareLinkFormat":"native","tcpPorts":["2012-2022","2027"],"clients":[{"email":"native@e","password":"secret","enable":true}]}`,
	}
	if err := db.Create(ib).Error; err != nil {
		t.Fatalf("seed Mieru inbound: %v", err)
	}

	raw := "mieru://QUJDRA==\nmierus://native%40e:secret@example.com?port=2012-2022&protocol=TCP#Mieru"
	want := []string{"mieru://QUJDRA=="}
	if got := splitLinkLines(raw); !reflect.DeepEqual(got, want) {
		t.Fatalf("native Mieru format = %#v, want %#v", got, want)
	}
}

func TestNormalizeGeneratedLinks_DeduplicatesAcrossEntries(t *testing.T) {
	entries := []string{
		"vless://same\nmieru://QUJDRA==\nmierus://user:pass@example.com?port=443&protocol=TCP#Mieru",
		"vless://same",
		"vmess://other",
		"vmess://other\n",
	}
	want := []string{
		"vless://same",
		"mierus://user:pass@example.com?port=443&protocol=TCP#Mieru",
		"vmess://other",
	}
	if got := normalizeGeneratedLinks(entries); !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeGeneratedLinks() = %#v, want %#v", got, want)
	}
}

// Two Host entries with different names must not advertise the same
// AmneziaWG tunnel twice. Different effective endpoints remain distinct.
func testAWGShareLink(remark, endpoint string) string {
	conf := "[Interface]\nPrivateKey = client-key\nAddress = 10.0.0.2/32\n\n# " +
		remark + "\n[Peer]\nPublicKey = server-key\nAllowedIPs = 0.0.0.0/0\nEndpoint = " + endpoint
	return "vpn://" + base64.RawURLEncoding.EncodeToString([]byte(conf))
}

func TestNormalizeGeneratedLinks_DeduplicatesAmneziaWGByConnection(t *testing.T) {
	first := testAWGShareLink("Host A", "vpn.example.com:51820")
	alias := testAWGShareLink("Host B", "vpn.example.com:51820")
	other := testAWGShareLink("Different endpoint", "vpn2.example.com:51820")
	want := []string{first, other}
	if got := normalizeGeneratedLinks([]string{first, alias, other}); !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized AWG links = %v, want %v", got, want)
	}
	if got := splitLinkLines(first + "\n" + alias + "\n" + other); !reflect.DeepEqual(got, want) {
		t.Fatalf("split AWG links = %v, want %v", got, want)
	}
}

func TestGeneratedLinkIdentity_LeavesNonAWGAndInvalidAWGUntouched(t *testing.T) {
	for _, link := range []string{"vless://user@host:443#remark", "vpn://not-base64%%", "vpn://Y29uZmln"} {
		if got := generatedLinkIdentity(link); got != link {
			t.Fatalf("generatedLinkIdentity(%q) = %q, want unchanged", link, got)
		}
	}
}

func TestSplitLinkLines_EmptyInputIsNil(t *testing.T) {
	if got := splitLinkLines(""); got != nil {
		t.Fatalf("splitLinkLines(\"\") = %#v, want nil", got)
	}
}

func TestSplitLinkLines_WhitespaceOnlyHasNoEntries(t *testing.T) {
	got := splitLinkLines("   \n\t  \n")
	if len(got) != 0 {
		t.Fatalf("splitLinkLines(whitespace) = %#v, want empty slice", got)
	}
}

func TestLinksForClient_UsesHostEndpoints(t *testing.T) {
	seedSubDB(t)
	inbound := seedSubInbound(t, "s-gate", "gate", 4431, 1, `{"network":"tcp","security":"none"}`)
	seedHost(t, &model.Host{
		InboundId: inbound.Id, Remark: "public", Address: "proxy.example.com",
		Port: 443, Security: "same",
	})

	links := NewLinkProvider().LinksForClient("req.example.com", inbound, "gate@e")

	if len(links) != 1 {
		t.Fatalf("links = %d, want 1: %v", len(links), links)
	}
	if !strings.Contains(links[0], "proxy.example.com:443") {
		t.Fatalf("link = %q, want the host endpoint proxy.example.com:443", links[0])
	}
}

func TestNodeRouteLinksIgnoreSubscriptionFormatExclusions(t *testing.T) {
	seedSubDB(t)
	inbound := seedSubInbound(t, "route-sub", "route", 4431, 1, wsTLSStream)
	seedHost(t, &model.Host{
		InboundId: inbound.Id, Address: "disabled.example.com", IsDisabled: true,
	})
	seedHost(t, &model.Host{
		InboundId: inbound.Id, Address: "node.example.com", Port: 8443, Security: "tls",
		Sni: "node-tls.example.com", Path: "/cascade", ExcludeFromSubTypes: []string{"raw"},
	})

	provider := NewLinkProvider()
	if links := provider.LinksForClient("panel.example.com", inbound, "route@e"); len(links) != 0 {
		t.Fatal("client link export included a host excluded from raw")
	}
	links, err := provider.NodeRouteLinks("panel.example.com", inbound, "route@e")
	if err != nil || len(links) != 1 {
		t.Fatalf("route links: got %d, error %v", len(links), err)
	}
	link, err := url.Parse(links[0])
	if err != nil {
		t.Fatal("invalid route link")
	}
	if link.Host != "node.example.com:8443" || link.Query().Get("security") != "tls" ||
		link.Query().Get("sni") != "node-tls.example.com" || link.Query().Get("path") != "/cascade" {
		t.Fatalf("route did not retain host, TLS and transport settings: %s", link.Redacted())
	}
}

// LinksForClient (per-client QR / links API) must use the clients-table UUID
// when the inbound settings JSON still embeds a stale id — same source as
// /inbounds/list and allLinks (#6436).
func TestLinksForClient_UsesClientsTableUUIDWhenSettingsStale(t *testing.T) {
	seedSubDB(t)
	db := database.GetDB()
	stale := "11111111-1111-1111-1111-111111111111"
	fresh := "22222222-2222-2222-2222-222222222222"
	settings := `{"clients":[{"id":"` + stale + `","email":"stale@e","subId":"subStale","enable":true}],"decryption":"none"}`
	ib := &model.Inbound{
		UserId: 1, Tag: "stale-uuid-qr", Enable: true, Listen: "203.0.113.5", Port: 4433,
		Protocol: model.VLESS, Remark: "StaleQR", Settings: settings,
		StreamSettings: `{"network":"tcp","security":"none","tcpSettings":{"header":{"type":"none"}}}`,
	}
	if err := db.Create(ib).Error; err != nil {
		t.Fatalf("seed inbound: %v", err)
	}
	client := &model.ClientRecord{Email: "stale@e", SubID: "subStale", UUID: fresh, Enable: true}
	if err := db.Create(client).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	if err := db.Create(&model.ClientInbound{ClientId: client.Id, InboundId: ib.Id}).Error; err != nil {
		t.Fatalf("seed client_inbound: %v", err)
	}

	links := NewLinkProvider().LinksForClient("req.example.com", ib, "stale@e")
	if len(links) != 1 {
		t.Fatalf("links = %d, want 1: %v", len(links), links)
	}
	if !strings.Contains(links[0], fresh) {
		t.Fatalf("link missing fresh UUID %q: %s", fresh, links[0])
	}
	if strings.Contains(links[0], stale) {
		t.Fatalf("link still carries stale settings UUID %q: %s", stale, links[0])
	}
}

func TestLinksForClient_SharedIngressDraftDoesNotExposeBackend(t *testing.T) {
	seedSubDB(t)
	inbound := seedSubInbound(t, "shared-sub", "shared", 18200, 1, wsTLSStream)
	inbound.Listen = "127.0.0.1"
	if err := database.GetDB().Save(inbound).Error; err != nil {
		t.Fatal(err)
	}
	draft := &model.Setting{Key: "sharedIngressDraftV1", Value: fmt.Sprintf(`{"groups":[{"port":2053,"inboundIds":[%d]}]}`, inbound.Id)}
	if err := database.GetDB().Create(draft).Error; err != nil {
		t.Fatal(err)
	}
	provider := NewLinkProvider()
	if links := provider.LinksForClient("panel.example.com", inbound, "shared@e"); len(links) != 0 {
		t.Fatalf("inactive shared route exposed %d client links", len(links))
	}
	if links := provider.LinksForInbounds("panel.example.com", []*model.Inbound{inbound}); len(links) != 0 {
		t.Fatalf("inactive shared route exposed %d exported links", len(links))
	}
}
