package podnet

import (
	"net"
	"net/http"
	"testing"
	"time"
)

func TestTransportWaitsForTheServerToAdmitConnections(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	probe.Close()

	served := make(chan error, 1)
	go func() {
		time.Sleep(1200 * time.Millisecond)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			served <- err
			return
		}
		served <- http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	}()

	client := &http.Client{Transport: Transport(), Timeout: 10 * time.Second}
	resp, err := client.Get("http://" + addr + "/")
	if err != nil {
		select {
		case listenErr := <-served:
			t.Fatalf("server could not take the port: %v", listenErr)
		default:
		}
		t.Fatalf("request failed instead of waiting for the server: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
