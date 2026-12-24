package domain

import (
	"testing"

	"github.com/FlukeJirayu/NOCT/internal/check"
)

func TestRegistrable(t *testing.T) {
	for host, want := range map[string]string{
		"example.com":            "example.com",
		"WWW.Example.COM.":       "example.com",
		"a.b.example.co.th":      "example.co.th",
		"shop.example.com.au":    "example.com.au",
		"my_app.example.com":     "example.com",
		"www.ตัวอย่าง.ไทย":       "xn--72c1a1bt4awk9o.xn--o3cw4h",
		"www.bücher.example.com": "example.com",
		"bücher.com":             "xn--bcher-kva.com",
		"xn--bcher-kva.com":      "xn--bcher-kva.com",
		"com":                    "", // a suffix, not a registration
		"co.th":                  "",
		"localhost":              "",
		"nas":                    "",
		"nas.lan":                "",
		"db.internal":            "",
		"printer.local":          "",
		"router.home.arpa":       "",
		"app.localhost":          "",
		"someone.github.io":      "", // given out by a company
		"abcdefghijklmnop.onion": "",
		"192.0.2.1":              "",
		"2001:db8::1":            "",
		"fe80::1%en0":            "",
		"":                       "",
		"a..com":                 "",
		"1.2.0.192.in-addr.arpa": "",
	} {
		if got := registrable(host); got != want {
			t.Errorf("registrable(%q) = %q, want %q", host, got, want)
		}
	}
	if got := Display("xn--bcher-kva.com"); got != "bücher.com" {
		t.Errorf("Display = %q", got)
	}
}

func TestOf(t *testing.T) {
	for _, tc := range []struct{ typ, config, want string }{
		{"http", `{"url":"https://user:pw@www.example.com:8443/x?y","domainExpiryAlert":true}`, "example.com"},
		{"http", `{"url":"https://[2001:db8::1]/","domainExpiryAlert":true}`, ""},
		{"http", `{"url":"https://www.example.com/","domainExpiryAlert":false}`, ""},
		{"http", `{"url":"https://www.example.com/"}`, ""}, // from before the option existed
		{"ping", `{"host":"example.com"}`, ""},
		{"push", `{}`, ""},
	} {
		cfg, err := check.Decode(tc.typ, tc.config)
		if err != nil {
			t.Fatal(err)
		}
		if got := Of(cfg); got != tc.want {
			t.Errorf("Of(%s %s) = %q, want %q", tc.typ, tc.config, got, tc.want)
		}
	}
}
