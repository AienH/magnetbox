package netx

import (
	"context"
	"net"
	"testing"
	"time"
)

// TestFallbackDialerFallsBackToDirect ensures that when the SOCKS5 endpoint is
// unreachable the dialer still connects directly instead of failing.
func TestFallbackDialerFallsBackToDirect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	// Port 1 is effectively guaranteed to refuse connections.
	d := NewFallbackDialer("127.0.0.1:1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("expected direct fallback to connect, got: %v", err)
	}
	conn.Close()
}

// TestFallbackDialerDirectWhenNoProxy verifies the no-proxy configuration still
// dials normally.
func TestFallbackDialerDirectWhenNoProxy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()

	go func() {
		c, err := ln.Accept()
		if err == nil {
			c.Close()
		}
	}()

	d := NewFallbackDialer("")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("direct dial failed: %v", err)
	}
	conn.Close()
}
