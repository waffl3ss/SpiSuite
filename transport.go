package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"
)

// LinkedIn sits behind Cloudflare bot management. Go's stock crypto/tls
// ClientHello (and Python/OpenSSL's) gets a 403 "Just a moment..." managed
// challenge before the login page is even served. Presenting a real Chrome
// TLS ClientHello over HTTP/2 passes, so every LinkedIn request goes through
// this transport. The User-Agent and client hints below must stay consistent
// with the Chrome ClientHello, otherwise the mismatch itself is a bot signal.

const (
	BrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36"
	BrowserSecChUa   = `"Chromium";v="142", "Google Chrome";v="142", "Not_A Brand";v="99"`
)

// browserTransport is an http.RoundTripper that speaks HTTP/2 over a uTLS
// connection mimicking Chrome. It optionally tunnels through an HTTP proxy
// (e.g. Burp) using CONNECT.
type browserTransport struct {
	h2    *http2.Transport
	proxy *url.URL
}

func newBrowserTransport(proxyURL *url.URL, dialTimeout time.Duration) *browserTransport {
	bt := &browserTransport{proxy: proxyURL}
	bt.h2 = &http2.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return bt.dialTLS(ctx, network, addr, dialTimeout)
		},
		ReadIdleTimeout: 30 * time.Second,
		PingTimeout:     15 * time.Second,
	}
	return bt
}

func (bt *browserTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, fmt.Errorf("browser transport only supports https, got %q", req.URL.Scheme)
	}
	return bt.h2.RoundTrip(req)
}

func (bt *browserTransport) dialTLS(ctx context.Context, network, addr string, dialTimeout time.Duration) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("bad address %q: %w", addr, err)
	}

	dialer := &net.Dialer{Timeout: dialTimeout}
	var rawConn net.Conn
	if bt.proxy != nil {
		rawConn, err = dialer.DialContext(ctx, "tcp", bt.proxy.Host)
		if err != nil {
			return nil, fmt.Errorf("connecting to proxy %s: %w", bt.proxy.Host, err)
		}
		if err := proxyConnect(rawConn, bt.proxy, addr); err != nil {
			rawConn.Close()
			return nil, err
		}
	} else {
		rawConn, err = dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, fmt.Errorf("connecting to %s: %w", addr, err)
		}
	}

	// InsecureSkipVerify keeps proxies like Burp working without installing
	// their CA, matching the tool's previous behavior.
	uconn := utls.UClient(rawConn, &utls.Config{ServerName: host, InsecureSkipVerify: true}, utls.HelloChrome_Auto)
	if dl, ok := ctx.Deadline(); ok {
		uconn.SetDeadline(dl)
	} else {
		uconn.SetDeadline(time.Now().Add(dialTimeout))
	}
	if err := uconn.HandshakeContext(ctx); err != nil {
		uconn.Close()
		return nil, fmt.Errorf("TLS handshake with %s failed: %w", addr, err)
	}
	uconn.SetDeadline(time.Time{})

	if proto := uconn.ConnectionState().NegotiatedProtocol; proto != "h2" {
		uconn.Close()
		return nil, fmt.Errorf("%s negotiated %q instead of h2 (if using a proxy, enable HTTP/2 in it)", addr, proto)
	}
	return uconn, nil
}

// proxyConnect issues an HTTP CONNECT on conn to open a tunnel to target.
func proxyConnect(conn net.Conn, proxy *url.URL, target string) error {
	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if proxy.User != nil {
		pass, _ := proxy.User.Password()
		creds := base64.StdEncoding.EncodeToString([]byte(proxy.User.Username() + ":" + pass))
		req += "Proxy-Authorization: Basic " + creds + "\r\n"
	}
	req += "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return fmt.Errorf("writing CONNECT to proxy: %w", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return fmt.Errorf("reading CONNECT response from proxy: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("proxy CONNECT to %s failed: %s", target, resp.Status)
	}
	return nil
}

// resolveProxy returns the proxy to use: the -proxy flag first, then the
// standard HTTPS_PROXY / https_proxy environment variables.
func resolveProxy(flagValue string) (*url.URL, error) {
	raw := strings.TrimSpace(flagValue)
	if raw == "" {
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				raw = v
				break
			}
		}
	}
	if raw == "" {
		return nil, nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy %q: %w", raw, err)
	}
	if u.Scheme != "http" {
		return nil, fmt.Errorf("unsupported proxy scheme %q (only http:// CONNECT proxies are supported)", u.Scheme)
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "8080")
	}
	return u, nil
}

// setBrowserNavHeaders applies headers Chrome sends on a top-level page load.
func setBrowserNavHeaders(req *http.Request) {
	req.Header.Set("User-Agent", BrowserUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Sec-Ch-Ua", BrowserSecChUa)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-User", "?1")
}

// setVoyagerHeaders applies the headers the LinkedIn web app sends on its
// internal Voyager API calls.
func setVoyagerHeaders(req *http.Request, csrfToken string) {
	req.Header.Set("User-Agent", BrowserUserAgent)
	req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Sec-Ch-Ua", BrowserSecChUa)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")
	req.Header.Set("X-Li-Lang", "en_US")
	req.Header.Set("Csrf-Token", csrfToken)
}
