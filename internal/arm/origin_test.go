package arm

import (
	"net/url"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://kv.vault.azure.net", "https://kv.vault.azure.net:443/secrets?api-version=7.4", true},
		{"https://kv.vault.azure.net:443", "https://kv.vault.azure.net/secrets", true},
		{"https://KV.Vault.Azure.Net", "HTTPS://kv.vault.azure.net:443/secrets", true},
		{"http://h", "http://h:80/x", true},
		{"https://kv.vault.azure.net", "https://other.vault.azure.net:443/secrets", false},
		{"https://kv.vault.azure.net", "http://kv.vault.azure.net/secrets", false},
		{"https://kv.vault.azure.net", "https://kv.vault.azure.net:8443/secrets", false},
		{"https://kv.vault.azure.net", "https://kv.vault.azure.net:443@evil.example/secrets", false},
	}
	for _, c := range cases {
		a, _ := url.Parse(c.a)
		b, _ := url.Parse(c.b)
		if got := SameOrigin(b, a); got != c.want {
			t.Errorf("SameOrigin(%s, %s) = %v, want %v", c.b, c.a, got, c.want)
		}
	}
}
