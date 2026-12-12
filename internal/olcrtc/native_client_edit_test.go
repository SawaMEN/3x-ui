package olcrtc

import (
	"bytes"
	"strings"
	"testing"
)

func TestNativeClientCRUDPreservesOtherFieldsAndUsage(t *testing.T) {
	original := testNativeRoomDocument(t)
	client := original.config.Clients[0]
	loc := client.Locations[0]
	loc.Name = "Edited"
	loc.Options = RoomOptions{}
	updated, err := original.updateNativeClient(client.ID, loc, &Quota{})
	if err != nil {
		t.Fatal(err)
	}
	saved := updated.config.Clients[0]
	if saved.Quota.TrafficGB != 0 || saved.Quota.UsedBytes != 123 || saved.Locations[0].Name != "Edited" ||
		saved.Locations[0].Options != (RoomOptions{}) || saved.Refresh != client.Refresh {
		t.Fatal("editing native client lost stored fields or failed to disable limits")
	}
	if !bytes.Contains(updated.source, []byte(`"future"`)) || !bytes.Contains(updated.source, []byte(`"extra"`)) {
		t.Fatal("unknown configuration fields were lost")
	}
	if original.config.Clients[0].Locations[0].Name != "Main" {
		t.Fatal("candidate edited the live configuration")
	}
	rotated, err := updated.rotateNativeClientKey(client.ID)
	if err != nil {
		t.Fatal(err)
	}
	key := rotated.config.Clients[0].Locations[0].Endpoint.Key
	if len(key) != 64 || key == strings.Repeat("ab", 32) {
		t.Fatal("room key was not rotated")
	}
	client.ID = "bob"
	created, err := rotated.createNativeClient(client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := created.createNativeClient(client); err == nil {
		t.Fatal("duplicate client accepted")
	}
	deleted, err := created.deleteNativeClient("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted.config.Clients) != 1 || deleted.config.Clients[0].ID != "bob" ||
		deleted.config.Clients[0].Quota.UsedBytes != 123 {
		t.Fatal("deletion changed an unrelated client")
	}
}

func TestNativeClientEditRejectsAdvancedLocations(t *testing.T) {
	doc := testNativeRoomDocument(t)
	loc := doc.config.Clients[0].Locations[0]
	loc.Transport.Payload = map[string]string{"advanced": "true"}
	if _, err := doc.updateNativeClient("alice", loc, nil); err == nil {
		t.Fatal("advanced location accepted by simple editor")
	}
	if _, err := doc.rotateNativeClientKey("missing"); err == nil {
		t.Fatal("missing client accepted")
	}
}
