package firewall

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"time"
)

type SOCKS5Proxy struct {
	ln    net.Listener
	scope *Scope
}

func StartSOCKS5(listenAddr string, scope *Scope) (*SOCKS5Proxy, error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	p := &SOCKS5Proxy{ln: ln, scope: scope}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p, nil
}

func (p *SOCKS5Proxy) Addr() string { return p.ln.Addr().String() }

func (p *SOCKS5Proxy) Close() error { return p.ln.Close() }

func (p *SOCKS5Proxy) serve(c net.Conn) {
	defer c.Close()
	// A stalled client must not hold its goroutine forever.
	_ = c.SetDeadline(time.Now().Add(120 * time.Second))
	header := make([]byte, 2)
	if _, err := io.ReadFull(c, header); err != nil || header[0] != 5 {
		return
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	_, _ = c.Write([]byte{5, 0})
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[1] != 1 {
		return
	}
	var host string
	switch req[3] {
	case 1:
		buf := make([]byte, 4)
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		host = net.IP(buf).String()
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return
		}
		name := make([]byte, int(n[0]))
		if _, err := io.ReadFull(c, name); err != nil {
			return
		}
		host = string(name)
	case 4:
		buf := make([]byte, 16)
		if _, err := io.ReadFull(c, buf); err != nil {
			return
		}
		host = net.IP(buf).String()
	default:
		_, _ = c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(c, portBuf[:]); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(portBuf[:])
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	dst, err := dialAllowed(context.Background(), dialer, p.scope, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		p.scope.report("socks_deny", host, strconv.Itoa(int(port)))
		_, _ = c.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer dst.Close()
	_ = c.SetDeadline(time.Time{})
	_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	go func() { _, _ = io.Copy(dst, c) }()
	_, _ = io.Copy(c, dst)
}
