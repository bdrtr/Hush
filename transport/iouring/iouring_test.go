//go:build linux

package iouring

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bdrtr/hush/transport"
)

type echoDispatcher struct{}

func (echoDispatcher) Dispatch(io transport.IO) {
	switch string(io.Path()) {
	case "/health":
		io.SetStatus(200)
		io.SetContentType("text/plain")
		_, _ = io.Write([]byte("ok"))
	case "/echo":
		io.SetStatus(200)
		io.SetContentType("application/json")
		_, _ = io.Write(io.Body())
	default:
		io.SetStatus(404)
		_, _ = io.Write([]byte("no"))
	}
}

func TestIOUringServesHTTP(t *testing.T) {
	if ok, reason := Available(64); !ok {
		t.Skipf("io_uring unavailable on this host: %s", reason)
	}

	tr := New(Options{Addr: "127.0.0.1:0", Entries: 256, Name: "hush-iou-test", MaxBodySize: 1 << 20})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = tr.Shutdown(context.Background())
	}()

	go func() { _ = tr.Serve(ctx, echoDispatcher{}) }()

	var addr string
	for i := 0; i < 400 && addr == ""; i++ {
		addr = tr.Addr()
		time.Sleep(5 * time.Millisecond)
	}
	if addr == "" {
		t.Fatal("io_uring transport did not bind")
	}

	client := &http.Client{Timeout: 3 * time.Second}
	base := "http://" + addr

	// GET /health
	resp, err := client.Get(base + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("health via io_uring: status=%d body=%q", resp.StatusCode, body)
	}

	// POST /echo — body round-trips through io_uring recv/send
	resp2, err := client.Post(base+"/echo", "application/json", strings.NewReader(`{"a":1}`))
	if err != nil {
		t.Fatalf("POST /echo: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || string(body2) != `{"a":1}` {
		t.Fatalf("echo via io_uring: status=%d body=%q", resp2.StatusCode, body2)
	}

	// 404
	resp3, err := client.Get(base + "/missing")
	if err != nil {
		t.Fatalf("GET /missing: %v", err)
	}
	io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != 404 {
		t.Fatalf("404 via io_uring: status=%d", resp3.StatusCode)
	}
}

func TestProbe(t *testing.T) {
	// Probe must never panic and must return a reason when false.
	ok, reason := Available(64)
	if !ok && reason == "" {
		t.Fatal("unavailable io_uring should give a reason")
	}
	t.Logf("io_uring available=%v reason=%q", ok, reason)
}
