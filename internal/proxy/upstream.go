package proxy

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var dnsHostname = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]+$`)

func validHathHost(authority string) bool {
	host, port, hasPort := strings.Cut(authority, ":")
	if hasPort {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	return len(host) <= 253 && strings.HasSuffix(strings.ToLower(host), ".hath.network") && dnsHostname.MatchString(host)
}

func accountOrigin(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Host) {
	case "e-hentai.org", "exhentai.org", "s.exhentai.org":
		return true
	}
	return false
}

func proxyClient(client *http.Client) *http.Client {
	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme == "https" && req.URL.User == nil && validHathHost(req.URL.Host) {
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				return errors.New("forbidden H@H redirect method")
			}
			req.Header.Del("Cookie")
			req.Header.Del("Authorization")
		} else if !accountOrigin(via[len(via)-1].URL) || !accountOrigin(req.URL) {
			return errors.New("forbidden upstream redirect")
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &http.Client{Transport: client.Transport, Timeout: client.Timeout, CheckRedirect: checkRedirect}
}
