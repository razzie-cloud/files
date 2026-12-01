package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/razzie-cloud/files/internal/config"
	"github.com/razzie-cloud/files/internal/store"
)

func TestShareRevocationNotifiesPeers(t *testing.T) {
	discovery := os.Getenv("TEST_NATS_DISCOVERY_URL")
	if discovery == "" {
		t.Skip("set TEST_NATS_DISCOVERY_URL to a disposable loopback broker with NATS")
	}
	u, err := url.Parse(discovery)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("TEST_NATS_DISCOVERY_URL must point to a disposable loopback broker")
	}
	cfg := config.Config{
		Origin: "https://files.test", ShareOrigin: "https://shared.test",
		NATSInstanceFrom: discovery, BrokerTokenFile: os.Getenv("TEST_NATS_BROKER_TOKEN_FILE"),
	}
	repo := shareListFixture()
	share := repo.shares[0]
	loader := func(ctx context.Context, id string) (shareSnapshot, error) {
		shares, err := repo.Shares(ctx, share.Owner, share.DirectoryID)
		if err != nil {
			return shareSnapshot{}, err
		}
		for _, current := range shares {
			if current.ID == id {
				return shareSnapshot{Share: current}, nil
			}
		}
		return shareSnapshot{}, store.ErrNotFound
	}
	start := func() *Server {
		s, err := New(cfg, repo, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- s.watchShareChanges(t.Context(), func() { close(ready) }) }()
		select {
		case <-ready:
		case err := <-done:
			t.Fatal("JetStream startup:", err)
		case <-time.After(5 * time.Second):
			t.Fatal("JetStream watch did not start")
		}
		return s
	}
	sender, peer := start(), start()
	for _, s := range []*Server{sender, peer} {
		if _, err := s.shares.get(t.Context(), share.ID, loader); err != nil {
			t.Fatal(err)
		}
	}
	request := shareListRequest(sender, http.MethodPost, cfg.Origin+"/directories/"+share.DirectoryID+"/shares/"+share.ID+"/remove", share.Owner, nil, false)
	if request.Code != http.StatusSeeOther {
		t.Fatal("share revocation returned", request.Code)
	}
	if _, err := sender.shares.get(t.Context(), share.ID, loader); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("local cache still authorizes revoked share:", err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(3 * time.Second)
	for {
		_, err := peer.shares.get(t.Context(), share.ID, loader)
		if errors.Is(err, store.ErrNotFound) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-ticker.C:
		case <-timeout:
			t.Fatal("peer kept the revoked share in its cache")
		}
	}
}
