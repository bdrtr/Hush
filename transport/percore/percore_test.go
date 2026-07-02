//go:build linux

package percore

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

func TestPerCoreServesHTTP(t *testing.T) {
	tr := New(Options{
		Addr:        "127.0.0.1:0",
		Cores:       []int{0, 1}, // two pinned acceptors sharing one REUSEPORT port
		Name:        "hush-pc-test",
		IdleTimeout: 2 * time.Second,
		MaxBodySize: 1 << 20,
	})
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
		t.Fatal("per-core transport did not bind")
	}

	client := &http.Client{Timeout: 3 * time.Second}
	base := "http://" + addr

	// Several requests exercise both listeners (kernel load-balances SO_REUSEPORT).
	for i := 0; i < 10; i++ {
		resp, err := client.Get(base + "/health")
		if err != nil {
			t.Fatalf("GET /health #%d: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(body) != "ok" {
			t.Fatalf("health: status=%d body=%q", resp.StatusCode, body)
		}
	}

	resp2, err := client.Post(base+"/echo", "application/json", strings.NewReader(`{"z":9}`))
	if err != nil {
		t.Fatalf("POST /echo: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || string(body2) != `{"z":9}` {
		t.Fatalf("echo: status=%d body=%q", resp2.StatusCode, body2)
	}
}
