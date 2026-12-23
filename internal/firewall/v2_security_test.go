package firewall

import (
	"net"
	"testing"
)

func TestDenyLocalPortsAndProxyUnsetGuard(t *testing.T) {
	sc, err := NewScope([]string{"127.0.0.1", "localhost"}, nil)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	sc.DenyLocalPorts("8765")

	if !sc.IsLocalPortDenied("127.0.0.1:8765") {
		t.Fatal("expected 127.0.0.1:8765 to be denied")
	}
	if !sc.IsLocalPortDenied("localhost:8765") {
		t.Fatal("expected localhost:8765 to be denied")
	}
	if sc.IsLocalPortDenied("127.0.0.1:8080") {
		t.Fatal("expected non-console loopback port 8080 to stay allowed")
	}
	if sc.AllowHostPort("127.0.0.1:8765") {
		t.Fatal("AllowHostPort must block denied console port")
	}
	if !sc.AllowDial("127.0.0.1", []net.IP{net.ParseIP("127.0.0.1")}) {
		t.Fatal("AllowDial on allowed loopback host without port should remain allowed")
	}
	if err := CheckCommand("curl -s http://127.0.0.1:8765/api/graph", sc); err == nil {
		t.Fatal("CheckCommand must block console URL http://127.0.0.1:8765/api/graph")
	}
	if err := CheckCommand("http_proxy= curl -s http://10.0.1.2/", sc); err == nil {
		t.Fatal("CheckCommand must block unsetting http_proxy")
	}
	if err := CheckCommand("HTTPS_PROXY='' curl -s http://10.0.1.2/", sc); err == nil {
		t.Fatal("CheckCommand must block unsetting HTTPS_PROXY")
	}
}
