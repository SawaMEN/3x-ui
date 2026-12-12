package olcrtc

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRoomProviderDefaultsAndLinks(t *testing.T) {
	tests := []struct{ provider, input, room, transport string }{
		{"salutejazz", "abcd1234:efgh5678", "abcd1234:efgh5678", "datachannel"},
		{"vkcalls", "https://vk.com/call/join/abcd?source=example", "https://vk.com/call/join/abcd", "vp8channel"},
		{"mtslink", "https://my.mts-link.ru/j/100/200?ice=both", "https://my.mts-link.ru/j/100/200?ice=both", "vp8channel"},
		{"dion", "https://dion.vc/event/demo_room?source=example", "demo_room", "vp8channel"},
		{"ktalk", "team.ktalk.ru/room", "https://team.ktalk.ru/room", "datachannel"},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			input := ClientInput{ClientID: "test", Carrier: tt.provider, RoomID: tt.input}
			if err := normalize(&input, defaultSettings()); err != nil {
				t.Fatal(err)
			}
			if input.RoomID != tt.room || input.Transport != tt.transport {
				t.Fatalf("got room %q and transport %q", input.RoomID, input.Transport)
			}
			room := Location{Carrier: input.Carrier, Name: "Test"}
			room.Endpoint.RoomID, room.Endpoint.Key = input.RoomID, input.Key
			room.Transport.Type = input.Transport
			want := "olcrtc://" + tt.provider + "?" + tt.transport + "@" + tt.room + "#" + input.Key + "$Test"
			if got := RoomLink(room); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestDefaultsPersistAndApplyToNewRooms(t *testing.T) {
	path := filepath.Join(t.TempDir(), "olcrtc", "defaults.json")
	want := Defaults{
		Carrier: "jitsi", Transport: "vp8channel", DNS: "9.9.9.9:53",
		JitsiBaseURL: "https://meet.example.org/group/", Options: RoomOptions{UDP: true, SessionMinutes: 45},
	}
	if err := writeDefaults(path, &want); err != nil {
		t.Fatal(err)
	}
	settings, err := readDefaults(path)
	if err != nil || settings != want {
		t.Fatalf("got %+v (%v), want %+v", settings, err, want)
	}
	input := ClientInput{ClientID: "test"}
	if err := normalize(&input, settings); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(input.RoomID, "https://meet.example.org/group/olcrtc-") ||
		input.Transport != "vp8channel" || input.DNS != "9.9.9.9:53" {
		t.Fatalf("saved defaults did not apply: %+v", input)
	}
	invalid := want
	invalid.Carrier = "ktalk"
	if err := writeDefaults(path, &invalid); err == nil {
		t.Fatal("incompatible transport was saved")
	}
	if latest, err := readDefaults(path); err != nil || latest != want {
		t.Fatalf("invalid update changed settings: %+v (%v)", latest, err)
	}
}

func TestInvalidProviderRoomFormats(t *testing.T) {
	for provider, room := range map[string]string{
		"jitsi":      "https://meet.example.org",
		"salutejazz": "abcd1234",
		"vkcalls":    "https://example.org/call/join/abcd",
		"mtslink":    "https://my.mts-link.ru/j/no-owner/200",
		"dion":       "https://dion.vc/other/room",
		"ktalk":      "https://team.ktalk.ru.example.org/room",
	} {
		if _, err := normalizeRoom(provider, room); err == nil {
			t.Errorf("%s unexpectedly accepted %q", provider, room)
		}
	}
}

func TestUDPOptionsFollowProviderAndTransport(t *testing.T) {
	options := RoomOptions{UDP: true}
	if err := validateRoomOptions("jitsi", "datachannel", options); err == nil {
		t.Fatal("Jitsi DataChannel has no datagram lane")
	}
	for _, pair := range [][2]string{{"jitsi", "vp8channel"}, {"salutejazz", "datachannel"}, {"mtslink", "vp8channel"}} {
		if err := validateRoomOptions(pair[0], pair[1], options); err != nil {
			t.Errorf("%s/%s: %v", pair[0], pair[1], err)
		}
	}
}
