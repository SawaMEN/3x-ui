package antidpi

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseSource(t *testing.T) {
	got, err := ParseSource("tspublock", strings.NewReader("# sample\n192.0.2.7/24\n192.0.2.0/24\n2001:db8::1\n"))
	want := []string{"192.0.2.0/24", "2001:db8::1/128"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	got, err = ParseSource("govips", strings.NewReader("create blacklist-v4 hash:net family inet\nadd blacklist-v4 192.0.2.0/24\n"))
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, input := range []string{"", "0.0.0.0/0", "bad", "::/0", "fe80::1%eth0"} {
		if _, err := ParseSource("tspublock", strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	if _, err := ParseSource("govips", strings.NewReader("add blacklist-v4 192.0.2.0/24\nflush blacklist-v4")); err == nil {
		t.Fatal("accepted unexpected ipset command")
	}
}

func TestSourceChange(t *testing.T) {
	old := []string{"192.0.2.0/24", "2001:db8::/32"}
	if err := ValidateSourceChange(old, old); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSourceChange(old, old[:1]); err == nil {
		t.Fatal("accepted disappearance of IPv6")
	}
	if err := ValidateSourceChange(old, nil); err == nil {
		t.Fatal("accepted empty list")
	}
}
