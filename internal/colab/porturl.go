package colab

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// ErrNoPortURL is why a runtime's proxy address cannot name another port.
var ErrNoPortURL = errors.New("the runtime proxy address does not start with a port")

// portLabel is the port prefix of the proxy host's first DNS label, as in
// https://8080-m-s-foo.bar.prod.colab.dev from Colab's VS Code extension.
var portLabel = regexp.MustCompile(`^\d{1,5}-`)

// PortURL is the runtime proxy's address for port: the connection's HTTPS
// address with the first label's port prefix replaced. Path, query and
// fragment are empty. An address without a port prefix is an error, since
// Colaunch does not guess how else the proxy might route ports.
func PortURL(conn *Connection, port int) (*url.URL, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid runtime port %d", port)
	}
	if conn == nil {
		return nil, ErrNoPortURL
	}
	u, err := url.Parse(conn.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Hostname() == "" {
		return nil, ErrNoPortURL
	}
	host := u.Hostname()
	first, rest, ok := strings.Cut(host, ".")
	if !ok || rest == "" || !portLabel.MatchString(first) {
		return nil, ErrNoPortURL
	}
	first = fmt.Sprint(port) + first[strings.IndexByte(first, '-'):]
	out := &url.URL{Scheme: u.Scheme, Host: first + "." + rest}
	if p := u.Port(); p != "" {
		out.Host += ":" + p
	}
	return out, nil
}

// SetProxyHeaders adds the runtime proxy's credentials to h, which an HTTP
// request to a PortURL needs.
func SetProxyHeaders(h http.Header, conn *Connection) {
	h.Set(proxyTokenHeader, conn.Token)
	h.Set(clientAgentHeader, ClientAgent)
}
