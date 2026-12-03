package colab

import (
	"errors"
	"testing"
)

func TestPortURL(t *testing.T) {
	for _, tc := range []struct {
		in   string
		port int
		want string
	}{
		{"https://8080-m-s-foo.bar.prod.colab.dev", 8188, "https://8188-m-s-foo.bar.prod.colab.dev"},
		{"https://8080-m-s-foo.bar.prod.colab.dev/some/path/?x=1#f", 1, "https://1-m-s-foo.bar.prod.colab.dev"},
		{"https://12345-abc.prod.colab.dev:8443/", 65535, "https://65535-abc.prod.colab.dev:8443"},
	} {
		u, err := PortURL(&Connection{URL: tc.in, Token: "t"}, tc.port)
		if err != nil || u.String() != tc.want || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			t.Errorf("PortURL(%q, %d) = %v, %v; want %s", tc.in, tc.port, u, err, tc.want)
		}
	}
	for _, in := range []string{
		"http://8080-m-s-foo.prod.colab.dev",       // plaintext
		"https://m-s-foo.prod.colab.dev",           // no port prefix
		"https://123456-m-s-foo.prod.colab.dev",    // six digits
		"https://8080m-s-foo.prod.colab.dev",       // no dash
		"https://127.0.0.1:443",                    // address
		"https://8080-localhost",                   // single label
		"https://user@8080-m-s-foo.prod.colab.dev", // credentials
		"wss://8080-m-s-foo.prod.colab.dev",
		"",
	} {
		if u, err := PortURL(&Connection{URL: in}, 8188); !errors.Is(err, ErrNoPortURL) {
			t.Errorf("PortURL(%q) = %v, %v; want ErrNoPortURL", in, u, err)
		}
	}
	if _, err := PortURL(nil, 8188); !errors.Is(err, ErrNoPortURL) {
		t.Error("nil connection accepted")
	}
	for _, port := range []int{0, -1, 65536} {
		if u, err := PortURL(&Connection{URL: "https://8080-m-s-foo.prod.colab.dev"}, port); err == nil {
			t.Errorf("port %d gave %v", port, u)
		}
	}
}
