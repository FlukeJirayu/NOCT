package notify

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// clientError makes the error of a failed HTTP request safe to show. It ends up in logs,
// lastError and the test endpoint's reply, but the request URL can hold a token, and Go quotes
// parts of the reply, such as a bad Location header, in which a server can repeat the request.
// So only errors that are known to have neither keep their text.
func clientError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Timeout() {
		return errors.New("timeout")
	}
	var network *net.OpError // refused, unreachable, unknown host
	if errors.As(err, &network) {
		return network
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return cert
	}
	if errors.Is(err, http.ErrSchemeMismatch) {
		return http.ErrSchemeMismatch
	}
	return errors.New("invalid reply from the server")
}

// statusText is like Response.Status, whose text comes from the server.
func statusText(code int) string {
	return strings.TrimSpace(strconv.Itoa(code) + " " + http.StatusText(code))
}
