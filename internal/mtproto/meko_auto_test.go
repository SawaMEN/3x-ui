package mtproto

import "testing"

func TestAutoMekoUsesLocalReadiness(t *testing.T) {
	for _, tc := range []struct {
		profile string
		ready   bool
		want    string
	}{
		{"auto", false, "meko-v3"},
		{"auto", true, "zapret2-v2"},
		{"meko-v3", true, "meko-v3"},
		{"zapret2-v3", false, "zapret2-v3"},
	} {
		if got := resolveMekoProfile(tc.profile, tc.ready); got != tc.want {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
	if normalizeMekoProfile("") != "meko-v3" || normalizeMekoProfile("auto") != "auto" {
		t.Fatal("legacy or auto migration changed")
	}
}
