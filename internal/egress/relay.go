package egress

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// DialFunc optionally routes an outbound connection through a jump-host tunnel.
// Returning (nil, nil) dials directly without any interception or filtering.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func dialThrough(ctx context.Context, dialer *net.Dialer, upstream DialFunc, network, addr string) (net.Conn, error) {
	if upstream != nil {
		conn, err := upstream(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if conn != nil {
			return conn, nil
		}
	}
	return dialer.DialContext(ctx, network, addr)
}

// HTTPRelay is a pure passthrough HTTP/CONNECT proxy that forwards traffic
// through an optional jump-host dialer with zero filtering or interception.
type HTTPRelay struct {
	ln  net.Listener
	srv *http.Server
}

func StartHTTPRelay(listenAddr string, upstream DialFunc) (*HTTPRelay, error) {
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 32,
		MaxConnsPerHost:     48,
		IdleConnTimeout:     60 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialThrough(ctx, dialer, upstream, network, addr)
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHost := r.Host
		if targetHost == "" {
			targetHost = r.URL.Host
		}
		if r.Method == http.MethodConnect {
			dst, err := dialThrough(r.Context(), dialer, upstream, "tcp", targetHost)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				_ = dst.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			src, _, err := hj.Hijack()
			if err != nil {
				_ = dst.Close()
				return
			}
			_, _ = src.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go func() { _, _ = io.Copy(dst, src); _ = dst.Close() }()
			go func() { _, _ = io.Copy(src, dst); _ = src.Close() }()
			return
		}
		outReq := r.Clone(r.Context())
		outReq.RequestURI = ""
		outReq.Header.Del("Proxy-Authorization")
		resp, err := transport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vv := range resp.Header {
			for _, v := range vv {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return &HTTPRelay{ln: ln, srv: srv}, nil
}

func (r *HTTPRelay) Addr() string { return r.ln.Addr().String() }

func (r *HTTPRelay) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return r.srv.Shutdown(ctx)
}

// SOCKSRelay is a pure passthrough SOCKS5 relay forwarding connections through
// an optional jump-host dialer with zero filtering or interception.
type SOCKSRelay struct {
	ln       net.Listener
	upstream DialFunc
}

func StartSOCKSRelay(listenAddr string, upstream DialFunc) (*SOCKSRelay, error) {
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	r := &SOCKSRelay{ln: ln, upstream: upstream}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go r.serve(c)
		}
	}()
	return r, nil
}

func (r *SOCKSRelay) Addr() string { return r.ln.Addr().String() }

func (r *SOCKSRelay) Close() error { return r.ln.Close() }

func (r *SOCKSRelay) serve(c net.Conn) {
	defer c.Close()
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
	dst, err := dialThrough(context.Background(), dialer, r.upstream, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer dst.Close()
	_ = c.SetDeadline(time.Time{})
	_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	go func() { _, _ = io.Copy(dst, c) }()
	_, _ = io.Copy(c, dst)
}
