package netproxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDirectAndSOCKSProxyURLValidation(t *testing.T) {
	for _, raw := range []string{"", "socks5://127.0.0.1:1080", "http://user:pass@127.0.0.1:8080", "https://127.0.0.1:8443"} {
		if _, err := DialFunc(raw); err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
	}
	for _, raw := range []string{"ftp://127.0.0.1", "socks5://", "://bad"} {
		if _, err := DialFunc(raw); err == nil {
			t.Fatalf("expected invalid proxy %q", raw)
		}
	}
}

func TestHTTPConnectProxyCarriesTrafficAndBasicAuth(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		c, err := echo.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "connect only", 405)
			return
		}
		if r.Header.Get("Proxy-Authorization") != "Basic dTpw" {
			http.Error(w, "unauthorized", 401)
			return
		}
		dst, err := net.Dial("tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		hj := w.(http.Hijacker)
		client, buf, err := hj.Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		defer dst.Close()
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		if buf.Reader.Buffered() > 0 {
			_, _ = io.CopyN(dst, buf, int64(buf.Reader.Buffered()))
		}
		go io.Copy(dst, client)
		_, _ = io.Copy(client, dst)
	}))
	defer proxy.Close()
	dial, err := DialFunc("http://u:p@" + proxy.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", echo.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ok" {
		t.Fatalf("echo=%q", buf)
	}
}
