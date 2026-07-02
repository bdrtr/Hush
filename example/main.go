// Command example is a runnable Hush server demonstrating the frozen public API.
// The same handlers run unchanged from the fasthttp baseline up to the io_uring /
// per-core tiers — flip WithTransport to climb the ladder.
package main

import (
	"log"
	"os"

	"github.com/bdrtr/hush"
	"github.com/bdrtr/hush/middleware"
)

// BidRequest is an RTB-style bid request body.
type BidRequest struct {
	AuctionID string  `json:"auction_id" validate:"required"`
	Floor     float64 `json:"floor"`
}

// BidResponse is the evaluated bid.
type BidResponse struct {
	Price      float64 `json:"price"`
	CampaignID string  `json:"campaign_id"`
}

func main() {
	// HUSH_TIER=net selects the portable raw tier; default is fasthttp. The same
	// handlers below run unchanged either way.
	tier := hush.TierFastHTTP
	switch os.Getenv("HUSH_TIER") {
	case "net":
		tier = hush.TierNet
	case "iouring":
		tier = hush.TierIOUring // probes; falls back to fasthttp if unavailable
	case "percore":
		tier = hush.TierPerCore // probes; falls back to fasthttp if unavailable
	}

	app := hush.New(
		hush.WithTransport(tier), // ← one line to TierIOUring / TierPerCore later
		hush.WithPrefork(false),
		hush.WithGOMEMLIMIT("2GiB"),
		hush.WithMaxBodySize(1<<20),
		hush.WithName("hush-example"),
		hush.WithOpenAPIInfo("Hush Example API", "0.1.0", "Ultra-low-latency RPC demo"),
	)

	// Optional built-in middleware. None of these are on the hot path unless added.
	app.Use(
		middleware.Recover(),
		middleware.RequestID(),
		middleware.SecureHeaders(),
	)

	// Type-safe RPC handler — codec and transport are invisible.
	hush.Handle(app, "POST", "/v1/bid",
		func(c *hush.Ctx, in *BidRequest) (*BidResponse, error) {
			if in.Floor < 0 {
				return nil, hush.NewError(422, "floor must be non-negative")
			}
			return &BidResponse{Price: in.Floor * 1.15, CampaignID: "c-42"}, nil
		},
		hush.WithSummary("Evaluate a bid"),
		hush.WithBody[BidRequest](),
		hush.WithResponse[BidResponse](200),
		hush.WithTags("rtb"),
	)

	app.GET("/health", func(c *hush.Ctx) { c.String(200, "ok") })
	app.GET("/users/:id", func(c *hush.Ctx) {
		c.String(200, "user "+c.Param("id"))
	})

	app.ServeSwaggerUI("/docs")
	app.ServeMetrics("/metrics")

	addr := os.Getenv("HUSH_ADDR")
	if addr == "" {
		addr = ":8091"
	}
	log.Printf("hush example listening on %s (docs at /docs)", addr)
	log.Fatal(app.Run(addr))
}
