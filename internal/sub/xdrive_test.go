package sub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/hiddify"
	"github.com/SawaMEN/3x-ui/v3/internal/util/json_util"
)

func TestXDriveSubscription(t *testing.T) {
	ib := &model.Inbound{Protocol: model.VLESS, Port: 443, Listen: "vpn.example.com", Settings: `{"decryption":"private-key","encryption":"public-key","clients":[]}`, StreamSettings: `{"network":"xdrive","security":"none","xdriveSettings":{"service":"local","remoteFolder":"/shared/tunnel"}}`}
	request := &SubService{}
	service := &SubJsonService{}
	client := model.Client{ID: "12345678-1234-1234-1234-123456789012", Email: "alice", Enable: true}
	if request.GetLink(ib, client.Email) != "" {
		t.Fatal("XDrive must not advertise an incomplete VLESS URI")
	}
	if !containsUnsupportedClashProtocol([]*model.Inbound{ib}) {
		t.Fatal("Clash cannot represent XDrive")
	}
	stream := json_util.RawMessage(ib.StreamSettings)
	raw := service.genVless(request, ib, stream, client, "")
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if config["mux"].(map[string]any)["enabled"] != true {
		t.Fatal("Xray subscription requires Mux")
	}
	request.nativeProfile = true
	raw = service.genVless(request, ib, stream, client, "")
	config = nil
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if config["mux"] != nil {
		t.Fatal("native profile must not enable Xray Mux.Cool")
	}
	translated, err := hiddify.TranslateOutbound(config)
	if err != nil {
		t.Fatal(err)
	}
	if translated["transport"].(map[string]any)["type"] != "xdrive" || translated["encryption"] != "public-key" {
		t.Fatalf("native subscription lost XDrive: %#v", translated)
	}
}

func TestPageXDriveFile(t *testing.T) {
	setupInfoNodeTestDB(t)
	req := NewSubService("").ForRequest("vpn.example.com")
	renderer := NewSubJsonService("", "", "", "", req)
	inbound := &model.Inbound{Id: 7, Protocol: model.VLESS, Port: 443, Enable: true, Remark: "XDrive", Settings: `{"decryption":"private-key","encryption":"public-key"}`, StreamSettings: `{"network":"xdrive","security":"none","xdriveSettings":{"service":"local","remoteFolder":"/shared/tunnel"}}`}
	client := model.Client{ID: "12345678-1234-1234-1234-123456789012", Email: "alice", Enable: true}
	profiles := &pageProfiles{renderer: renderer, xray: true}
	profiles.collect(req, inbound, client)
	if len(profiles.files) != 1 || profiles.files[0].Format != "Xray" || !strings.Contains(profiles.files[0].Config, "xdrive") || strings.Contains(profiles.files[0].Config, "private-key") {
		t.Fatal("missing or incorrect XDrive client download")
	}
	req.hostsByInbound = map[int][]*model.Host{7: {{Id: 1, InboundId: 7, Address: "closed.example", ExcludeFromSubTypes: []string{"json"}}}}
	profiles.files = nil
	profiles.seen = nil
	profiles.collect(req, inbound, client)
	if len(profiles.files) != 0 {
		t.Fatal("JSON host exclusion was ignored")
	}
}
