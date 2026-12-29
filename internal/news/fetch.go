// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package news

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html/charset"
)

const (
	userAgent = "Mozilla/5.0 (compatible; feed-reader/1.0)"
	maxBody   = 12 << 20
	hubScheme = "rsshub:"
	// hubAtOnce is how many requests RSSHub gets at a time. Many of its routes
	// open a browser, which takes 200 MB or more on a server that has 2 GB.
	hubAtOnce = 2
)

// fetcher gets pages of the web, and feeds of the owner's RSSHub.
type fetcher struct {
	client    *http.Client // reaches public addresses only
	hub       string       // RSSHUB_URL, or ""
	hubClient *http.Client
	hubSlots  chan struct{} // a place for each request to RSSHub
	rules     hubRules
}

var errNoHub = errors.New("this site can only be read through RSSHub, and RSSHUB_URL is unset")

// newFetcher returns a fetcher. Feeds name the pages it opens, so it must not
// reach what only the server can, such as another container or the cloud's
// metadata address; local lifts that for tests.
func newFetcher(hub string, local bool) *fetcher {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if !local {
		t.DialContext = dialPublic(proxies())
	}
	t.MaxResponseHeaderBytes = 1 << 20
	return &fetcher{
		client:    &http.Client{Transport: t, Timeout: 30 * time.Second},
		hub:       strings.TrimRight(hub, "/"),
		hubClient: &http.Client{Transport: noProxy(), Timeout: 75 * time.Second, CheckRedirect: sameHost}, // some routes open a browser
		hubSlots:  make(chan struct{}, hubAtOnce),
	}
}

// proxies returns the addresses of the proxies that the environment names.
func proxies() []string {
	var out []string
	for _, scheme := range []string{"http", "https"} {
		r, _ := http.NewRequest(http.MethodGet, scheme+"://example.com/", nil)
		if p, err := http.ProxyFromEnvironment(r); err == nil && p != nil {
			port := cmp.Or(p.Port(), map[string]string{"http": "80", "https": "443"}[p.Scheme], "1080")
			out = append(out, net.JoinHostPort(p.Hostname(), port))
		}
	}
	return out
}

// dialPublic dials public addresses, checked once their names are resolved,
// and the proxies. A proxy decides itself what it connects to, but not every
// address goes through it.
func dialPublic(proxies []string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	open := &net.Dialer{Timeout: 10 * time.Second}
	public := &net.Dialer{Timeout: 10 * time.Second, Control: publicOnly}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if slices.Contains(proxies, addr) {
			return open.DialContext(ctx, network, addr)
		}
		return public.DialContext(ctx, network, addr)
	}
}

// sameHost keeps RSSHub, whose client may reach any address, from sending it
// elsewhere.
func sameHost(r *http.Request, via []*http.Request) error {
	if r.URL.Host != via[0].URL.Host || len(via) > 5 {
		return errors.New("RSSHub answers with another site's address")
	}
	return nil
}

// noProxy is for RSSHub, which runs beside the server.
func noProxy() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}

var sharedNet = netip.MustParsePrefix("100.64.0.0/10")

func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	a := ap.Addr().Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || sharedNet.Contains(a) {
		return fmt.Errorf("%s is not a public address", a)
	}
	return nil
}

// page is an answer, its body in UTF-8.
type page struct {
	url       *url.URL // after redirects
	kind      string   // the media type
	body      []byte
	etag, mod string
	same      bool // 304: nothing new since etag or mod
}

// statusError is an answer other than 200 and 304.
type statusError struct {
	code int
	wait time.Duration // from Retry-After
	msg  string        // what RSSHub says went wrong
}

func (e *statusError) Error() string {
	if e.msg != "" {
		return "RSSHub: " + e.msg
	}
	return fmt.Sprintf("the site answered %d %s", e.code, http.StatusText(e.code))
}

// get fetches addr, a web address or rsshub:/route. etag and mod, from the
// last answer, let the server say that nothing changed. With a *statusError
// the page is there too, without a body, to say where addr led.
func (f *fetcher) get(ctx context.Context, addr, etag, mod string) (*page, error) {
	client, target := f.client, addr
	route, hub := strings.CutPrefix(addr, hubScheme)
	if hub {
		if f.hub == "" {
			return nil, errNoHub
		}
		client, target = f.hubClient, f.hub+route
		select {
		case f.hubSlots <- struct{}{}:
			defer func() { <-f.hubSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("%s is not a web address", addr)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/atom+xml, application/rss+xml, application/feed+json, application/xml;q=0.9, text/html;q=0.8, */*;q=0.5")
	req.Header.Set("Accept-Language", "en, zh;q=0.9, *;q=0.5")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if mod != "" {
		req.Header.Set("If-Modified-Since", mod)
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address, which the page shows already
		}
		return nil, err
	}
	defer resp.Body.Close()
	p := &page{url: resp.Request.URL, etag: resp.Header.Get("ETag"), mod: resp.Header.Get("Last-Modified")}
	if resp.StatusCode == http.StatusNotModified {
		p.same = true
		return p, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		e := &statusError{code: resp.StatusCode, wait: retryAfter(resp.Header)}
		if hub {
			e.msg = hubMessage(raw)
		}
		return p, e
	}
	if len(raw) > maxBody {
		return nil, errors.New("the answer is too large")
	}
	ct := resp.Header.Get("Content-Type")
	p.kind = strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	if p.body = raw; !strings.HasPrefix(p.kind, "image/") {
		p.body = toUTF8(raw, ct)
	}
	return p, nil
}

func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || n < 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, 24*time.Hour)
}

var xmlEncoding = regexp.MustCompile(`^\s*<\?xml[^>]*encoding=["']([\w.:-]+)["']`)

// toUTF8 decodes raw, which many Chinese sites send in GBK, and drops the
// control characters that XML does not allow and feeds contain anyway.
func toUTF8(raw []byte, contentType string) []byte {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	head := raw[:min(len(raw), 1024)]
	var r io.Reader
	if m := xmlEncoding.FindSubmatch(head); m != nil {
		r, _ = charset.NewReaderLabel(string(m[1]), bytes.NewReader(raw))
	} else if strings.Contains(contentType, "json") {
		r = nil // JSON is UTF-8
	} else {
		r, _ = charset.NewReader(bytes.NewReader(raw), contentType)
	}
	if r != nil {
		if out, err := io.ReadAll(r); err == nil {
			raw = out
		}
	}
	return bytes.Map(func(c rune) rune {
		if c < ' ' && c != '\n' && c != '\t' && c != '\r' || c == '\ufffe' || c == '\uffff' {
			return -1
		}
		return c
	}, raw)
}
