package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProbeEndpointHealthDetectsFastAndWedgedHTTP(t *testing.T) {
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer fast.Close()

	ok, rtt := probeEndpointHealth(context.Background(), []string{fast.URL}, time.Second)
	if !ok || rtt > 500*time.Millisecond {
		t.Fatalf("fast HTTP endpoint = (ok=%v, rtt=%s), want ok=true fast", ok, rtt)
	}

	wedged := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer wedged.Close()

	ok2, _ := probeEndpointHealth(context.Background(), []string{wedged.URL}, 120*time.Millisecond)
	if ok2 {
		t.Fatalf("wedged HTTP endpoint timing out past probe budget must report ok=false")
	}
}
