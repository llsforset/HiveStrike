package firewall

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

var _, fakeIPNet, _ = net.ParseCIDR("198.18.0.0/15")

func proxyDenyMessage(scope *Scope, targetHost string) string {
	h := normalizeHost(splitHostPort(targetHost))
	if h == "pypi.org" || h == "files.pythonhosted.org" || strings.HasSuffix(h, ".pypi.org") {
		return "[HIVESTRIKE_OFFLINE: container has no PyPI/internet access — do NOT run pip install; use preinstalled tools and Python packages]"
	}
	for _, ip := range scope.Resolve(h) {
		if fakeIPNet != nil && fakeIPNet.Contains(ip) {
			return "[HIVESTRIKE_SCOPE_GUARD: " + ip.String() + " is a host-proxy fake-IP for a nonexistent DNS name, NOT a target service — use ONLY your assigned target IP]"
		}
	}
	return "[HIVESTRIKE_SCOPE_GUARD: platform boundary control, NOT target WAF — do not bypass]"
}

type ScopeProxy struct {
	ln  net.Listener
	srv *http.Server
}

type proxyChallengeKey struct{}

func challengeFromProxyAuth(r *http.Request, scope *Scope) string {
	hdr := strings.TrimSpace(r.Header.Get("Proxy-Authorization"))
	if hdr == "" || !strings.HasPrefix(strings.ToLower(hdr), "basic ") {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(hdr[6:]))
	if err != nil {
		return ""
	}
	parts := strings.SplitN(string(raw), ":", 2)
	if len(parts) != 2 {
		return ""
	}
	return scope.ChallengeForProxyToken(parts[1])
}

func StartScopeProxy(listenAddr string, scope *Scope) (*ScopeProxy, error) {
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
			return dialAllowed(ctx, dialer, scope, network, addr)
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHost := r.Host
		if targetHost == "" {
			targetHost = r.URL.Host
		}
		if scope.IsLocalPortDenied(targetHost) {
			scope.report("scope_dial", targetHost, "denied local engine port")
			http.Error(w, proxyDenyMessage(scope, targetHost), http.StatusForbidden)
			return
		}
		cid := challengeFromProxyAuth(r, scope)
		if cid != "" {
			if !scope.AllowsForChallenge(cid, targetHost, nil) {
				scope.reportFor(cid, "scope_dial", targetHost, "outside challenge scope")
				http.Error(w, proxyDenyMessage(scope, targetHost), http.StatusForbidden)
				return
			}
		} else if !scope.AllowDial(targetHost, nil) {
			http.Error(w, proxyDenyMessage(scope, targetHost), http.StatusForbidden)
			return
		}
		if r.Method == http.MethodConnect {
			handleConnect(w, scope, targetHost, cid)
			return
		}
		ctx := r.Context()
		if cid != "" {
			ctx = context.WithValue(ctx, proxyChallengeKey{}, cid)
		}
		outReq := r.Clone(ctx)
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
	return &ScopeProxy{ln: ln, srv: srv}, nil
}

func dialAllowed(ctx context.Context, dialer *net.Dialer, scope *Scope, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host, port = addr, ""
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, r := range resolved {
			ips = append(ips, r.IP)
		}
	}
	if scope.IsLocalPortDenied(addr) {
		return nil, fmt.Errorf("HIVESTRIKE_SCOPE_GUARD denied %s (engine port)", addr)
	}
	cid, _ := ctx.Value(proxyChallengeKey{}).(string)
	allow := func(h string, list []net.IP) bool {
		if cid != "" {
			return scope.AllowsForChallenge(cid, h, list)
		}
		return scope.Allows(h, list)
	}
	if !allow(host, ips) {
		return nil, fmt.Errorf("HIVESTRIKE_SCOPE_GUARD denied %s", host)
	}
	// Dial the address that was judged, never the name again. When a name has
	// several addresses, try each allowed one in turn.
	var firstErr error
	for _, ip := range ips {
		if !allow(host, []net.IP{ip}) {
			continue
		}
		hp := net.JoinHostPort(ip.String(), port)
		if scope.IsLocalPortDenied(hp) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, hp)
		if err == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, fmt.Errorf("HIVESTRIKE_SCOPE_GUARD denied %s", host)
}

func handleConnect(w http.ResponseWriter, scope *Scope, targetHost, cid string) {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	ctx := context.Background()
	if cid != "" {
		ctx = context.WithValue(ctx, proxyChallengeKey{}, cid)
	}
	dst, err := dialAllowed(ctx, dialer, scope, "tcp", targetHost)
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
}

func (p *ScopeProxy) Addr() string { return p.ln.Addr().String() }

func (p *ScopeProxy) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return p.srv.Shutdown(ctx)
}
