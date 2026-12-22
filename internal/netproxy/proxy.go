package netproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	xproxy "golang.org/x/net/proxy"
)

type DialContext func(context.Context, string, string) (net.Conn, error)

func DialFunc(raw string) (DialContext, error) {
	if raw == "" {
		d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		return d.DialContext, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid proxy URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h":
		base := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		dialer, err := xproxy.FromURL(u, base)
		if err != nil {
			return nil, err
		}
		if d, ok := dialer.(xproxy.ContextDialer); ok {
			return d.DialContext, nil
		}
		return func(ctx context.Context, network, address string) (net.Conn, error) {
			type result struct {
				conn net.Conn
				err  error
			}
			ch := make(chan result, 1)
			go func() { c, err := dialer.Dial(network, address); ch <- result{c, err} }()
			select {
			case <-ctx.Done():
				// Close a connection that completes after the caller gave up.
				go func() {
					if r := <-ch; r.conn != nil {
						_ = r.conn.Close()
					}
				}()
				return nil, ctx.Err()
			case r := <-ch:
				return r.conn, r.err
			}
		}, nil
	case "http", "https":
		return httpConnectDialer(u), nil
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
}

func httpConnectDialer(proxyURL *url.URL) DialContext {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		proxyAddress := proxyURL.Host
		if _, _, err := net.SplitHostPort(proxyAddress); err != nil {
			if proxyURL.Scheme == "https" {
				proxyAddress = net.JoinHostPort(proxyURL.Hostname(), "443")
			} else {
				proxyAddress = net.JoinHostPort(proxyURL.Hostname(), "8080")
			}
		}
		d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		conn, err := d.DialContext(ctx, network, proxyAddress)
		if err != nil {
			return nil, err
		}
		if proxyURL.Scheme == "https" {
			tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname(), MinVersion: tls.VersionTLS12})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				conn.Close()
				return nil, err
			}
			conn = tlsConn
		}
		req := &http.Request{Method: http.MethodConnect, URL: &url.URL{}, Host: address, Header: make(http.Header)}
		if proxyURL.User != nil {
			password, _ := proxyURL.User.Password()
			token := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
			req.Header.Set("Proxy-Authorization", "Basic "+token)
		}
		if deadline, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(deadline)
		}
		if err := req.Write(conn); err != nil {
			conn.Close()
			return nil, err
		}
		reader := bufio.NewReader(conn)
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			conn.Close()
			return nil, err
		}
		_ = resp.Body.Close()
		_ = conn.SetDeadline(time.Time{})
		if resp.StatusCode != http.StatusOK {
			conn.Close()
			return nil, fmt.Errorf("proxy CONNECT returned %s", resp.Status)
		}
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
