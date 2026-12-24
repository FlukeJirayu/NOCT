// Package domain reads when the registration of a domain name expires, from the registry over
// RDAP (RFC 9082 and 9083), and warns before it does.
package domain

import (
	"net/netip"
	"net/url"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"github.com/FlukeJirayu/NOCT/internal/check"
)

// Lenient about underscores, which real host names have.
var toASCII = idna.New(idna.MapForLookup(), idna.StrictDomainName(false))

// Of is the domain name to watch for a monitor, or "": only an http monitor with the option on
// and a public domain has one.
func Of(cfg check.Config) string {
	if cfg.HTTP == nil || !cfg.HTTP.DomainExpiryAlert {
		return ""
	}
	u, err := url.Parse(cfg.HTTP.URL)
	if err != nil {
		return ""
	}
	return registrable(u.Hostname())
}

// registrable is the part of host that somebody registered, such as example.co.th for
// www.example.co.th, in lower case and punycode. It is "" for an IP address, a single label and
// a suffix that is not in the public part of the public suffix list: a local one such as .lan, or
// one that a company gives out names under, where the user has no registration to renew.
func registrable(host string) string {
	host = strings.TrimSuffix(host, ".")
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	host, err := toASCII.ToASCII(host)
	if err != nil {
		return ""
	}
	suffix, public := publicsuffix.PublicSuffix(host)
	if !public || suffix == "onion" || suffix == "arpa" || strings.HasSuffix(suffix, ".arpa") {
		return ""
	}
	name, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return name
}

// Display is name as people write it: punycode turned back into letters.
func Display(name string) string {
	if s, err := idna.Punycode.ToUnicode(name); err == nil {
		return s
	}
	return name
}
