package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/razzie-cloud/files/internal/brokerdiscovery"
	"github.com/razzie-cloud/files/internal/logging"
)

const shareChangeBucket = "FILES_CACHE"
const shareChangeKey = "shares"

// StartShareNotifications keeps JetStream I/O off the request path. The share
// cache still expires normally if discovery or JetStream is unavailable.
func (s *Server) StartShareNotifications(ctx context.Context) func() {
	if s.shares.changes == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		unavailable := false
		for ctx.Err() == nil {
			err := s.watchShareChanges(ctx, func() {
				if unavailable {
					slog.Info("Share cache notifications recovered", "event", "share.cache_notifications_recovered")
					unavailable = false
				}
			})
			if ctx.Err() != nil {
				return
			}
			if !unavailable {
				attrs := append([]any{"event", "share.cache_notifications_unavailable"}, logging.ErrorAttrs(err)...)
				slog.Warn("Share cache notifications unavailable", attrs...)
				unavailable = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s *Server) watchShareChanges(ctx context.Context, ready func()) error {
	cfg := s.Config
	uri, credentials, err := brokerdiscovery.FetchNATS(ctx, cfg.NATSInstanceFrom, brokerdiscovery.Options{TokenFile: cfg.BrokerTokenFile, CAFile: cfg.BrokerCAFile})
	if err != nil {
		return logging.Wrap("nats_discovery", err)
	}
	closed := make(chan struct{})
	nc, err := nats.Connect(uri, nats.UserCredentialBytes(credentials), nats.Timeout(2*time.Second), nats.NoReconnect(),
		nats.ClosedHandler(func(*nats.Conn) { close(closed) }),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			slog.Debug("Share cache notification error", "event", "share.cache_notification_error", "error_kind", logging.Kind(err))
		}))
	if err != nil {
		return logging.Wrap("nats_connect", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc, jetstream.WithDefaultTimeout(2*time.Second))
	if err != nil {
		return logging.Wrap("jetstream_init", err)
	}
	kv, err := js.CreateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: shareChangeBucket, Storage: jetstream.MemoryStorage, TTL: shareCacheTTL})
	if err != nil {
		return logging.Wrap("jetstream_bucket", err)
	}
	watcher, err := kv.Watch(ctx, shareChangeKey, jetstream.UpdatesOnly())
	if err != nil {
		return logging.Wrap("jetstream_watch", err)
	}
	defer watcher.Stop()
	// Any change during a disconnected period may have missed this replica.
	s.shares.invalidate()
	ready()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-closed:
			return logging.Wrap("nats_connect", errors.New("NATS connection closed"))
		case update, ok := <-watcher.Updates():
			if !ok {
				return logging.Wrap("jetstream_watch", errors.New("JetStream watch closed"))
			}
			if update != nil {
				s.shares.invalidate()
			}
		case <-s.shares.changes:
			if _, err := kv.Put(ctx, shareChangeKey, nil); err != nil {
				s.shares.signalChange()
				return logging.Wrap("jetstream_publish", err)
			}
		}
	}
}
