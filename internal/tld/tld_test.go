package tld

import "testing"

func TestIsLocalAndAllowed(t *testing.T) {
	for _, host := range []string{"shop.local", "a.b.test", "app.localhost", "x.internal", "demo.example"} {
		if !IsLocal(host) {
			t.Errorf("IsLocal(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"", ".local", "local", "example.com", "shop.local.", "a.org"} {
		if IsLocal(host) {
			t.Errorf("IsLocal(%q) = true, want false", host)
		}
	}

	got := Allowed()
	got[0] = "mutated"
	if !IsAllowed("local") || IsAllowed("mutated") {
		t.Fatal("Allowed() must return a defensive copy")
	}
}
