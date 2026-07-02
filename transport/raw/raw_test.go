package raw

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bdrtr/hush/transport"
)

// echoDispatcher is a minimal transport.Dispatcher for exercising the raw serve loop.
type echoDispatcher struct{}

func (echoDispatcher) Dispatch(io transport.IO) {
	switch string(io.Path()) {
	case "/health":
		io.SetStatus(200)
		io.SetContentType("text/plain")
		_, _ = io.Write([]byte("ok"))
	case "/echo":
		io.SetStatus(201)
		io.SetContentType("application/json")
		_, _ = io.Write(io.Body())
	case "/q":
		io.SetStatus(200)
		_, _ = io.Write(io.QueryArg("name"))
	default:
		io.SetStatus(404)
		_, _ = io.Write([]byte("nope"))
	}
}

func TestRawTransportServesHTTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	tr := New(Options{IdleTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second, Name: "hush-test", MaxBodySize: 1 << 20})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = tr.serveListener(ctx, echoDispatcher{}, ln) }()

	// A single client with keep-alive exercises the connection reuse loop.
	client := &http.Client{Timeout: 2 * time.Second}
	base := "http://" + addr

	// GET /health
	resp, err := client.Get(base + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("health: status=%d body=%q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Server"); got != "hush-test" {
		t.Fatalf("Server header = %q", got)
	}

	// POST /echo — body round-trips, status 201 (over the same kept-alive conn)
	resp2, err := client.Post(base+"/echo", "application/json", strings.NewReader(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 201 || string(body2) != `{"x":1}` {
		t.Fatalf("echo: status=%d body=%q", resp2.StatusCode, body2)
	}

	// Query arg parsing.
	resp3, err := client.Get(base + "/q?name=hush")
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if string(body3) != "hush" {
		t.Fatalf("query: body=%q", body3)
	}

	// 404
	resp4, err := client.Get(base + "/missing")
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp4.Body)
	resp4.Body.Close()
	if resp4.StatusCode != 404 {
		t.Fatalf("404: status=%d", resp4.StatusCode)
	}
}

func TestRawShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr := New(Options{Name: "hush-test"})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- tr.serveListener(ctx, echoDispatcher{}, ln) }()
	time.Sleep(50 * time.Millisecond)
	cancel() // cancelling ctx closes the listener; serveListener returns nil
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("serveListener returned %v, want nil on ctx cancel", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serveListener did not return after ctx cancel")
	}
}
