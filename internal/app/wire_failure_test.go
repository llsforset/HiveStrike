package app

import (
	"net"
	"strings"
	"testing"
)

// When the engine cannot start, the operator is told why in one line and the
// command ends with the code the watchdog leaves alone. That holds when what
// failed is the egress proxy: it binds a port, and another process may hold
// it. The teardown then runs on an engine that was only half built, and it
// must not trip over the parts that do not exist, or the reason is lost
// behind a panic.
func TestAnEngineWhoseProxyPortIsTakenSaysSoAndDoesNotPanic(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer held.Close()
	cfg := testConfig(t)
	cfg.ProxyListenAddr = held.Addr().String()
	_, err = Wire(Options{
		Config: cfg, Local: true, Scripted: true,
		CatalogPath: "../../arsenal/catalog.yaml",
		Logf:        func(format string, args ...any) {},
	})
	if err == nil {
		t.Fatalf("the engine does not start on a port another process holds")
	}
	// The reason names the address, so that the operator knows what to free.
	if !strings.Contains(err.Error(), held.Addr().String()) {
		t.Fatalf("the reason names the address that could not be taken: %q", err)
	}
}

// The teardown is safe on an engine that has nothing built yet: it is what
// runs when Wire fails early, and it must not be the thing that fails.
func TestTheTeardownDoesNothingOnAnEngineThatWasNotBuilt(t *testing.T) {
	a := &App{guardStop: make(chan struct{})}
	a.close()
	// Twice: the second call finds everything closed already.
	a.close()
}
