package plugins

import (
	"net/url"
	"strings"

	"colaunch/internal/agent"
)

// Keep the runtime supervisor from treating a user's task as an abandoned
// tunnel or gateway when restoring a session.
func internalServiceID(id string) bool {
	return strings.HasPrefix(id, agent.GatewayPrefix) || strings.HasPrefix(id, agent.SharePrefix) || strings.HasPrefix(id, agent.DomainPrefix)
}

// HTTP distinguishes services that can be forwarded over the kernel relay
// and served by the authenticated gateway from raw TCP sockets.
func (k PortKind) HTTP() bool {
	switch k {
	case PortOpenAI, PortComfy, PortWeb, PortAPI:
		return true
	}
	return false
}

// APIBase returns a client base URL for this port at an existing origin.
// A Web port's Path opens its UI and may include a session-specific query.
// Only native API ports opt into using Path as a base for API calls.
func (p Port) APIBase(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ""
	}
	base := u.Scheme + "://" + u.Host
	switch p.Kind {
	case PortOpenAI:
		return base + "/v1"
	case PortComfy, PortWeb:
		return base
	case PortAPI:
		if validAPIPath(p.Path) {
			return base + strings.TrimRight(p.Path, "/")
		}
	}
	return ""
}

func validAPIPath(path string) bool {
	return agent.ValidGatewayBase(string(PortAPI), path)
}
