package infra

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
)

const (
	mb = 1024 * 1024
)

// StreamConfig defines a JetStream stream to be created at startup.
type StreamConfig struct {
	Name       string
	Subjects   []string
	Storage    nats.StorageType
	MaxAge     time.Duration
	Retention  nats.RetentionPolicy
	MaxMsgSize int32 // 0 = server default
	MaxBytes   int64 // 0 = unlimited
}

// Streams defines the NATS JetStream streams used by the system.
//
// ONLINE_PUSH uses LimitsPolicy because its consumers are ephemeral
// (one per WebSocket connection, for both users and agents). Under
// InterestPolicy a message is discarded the instant no consumer
// exists, so any brief gap between Subscribe and the first message
// causes silent data loss. LimitsPolicy keeps messages until MaxAge
// expires (60 s), giving ephemeral consumers a safe window.
//
// MESSAGES, UPDATES, and AGENT_PUSH use InterestPolicy with durable
// consumer groups. OFFLINE_PUSH uses WorkQueuePolicy so tasks published
// before an FCM-enabled Worker starts are retained for bounded delivery.
var Streams = []StreamConfig{
	{Name: "MESSAGES", Subjects: []string{"msg.>"}, Storage: nats.FileStorage, MaxAge: 7 * 24 * time.Hour, Retention: nats.InterestPolicy, MaxMsgSize: 1 * mb},
	{Name: "UPDATES", Subjects: []string{"update.>"}, Storage: nats.FileStorage, MaxAge: 7 * 24 * time.Hour, Retention: nats.InterestPolicy, MaxMsgSize: 1 * mb},
	{Name: "ONLINE_PUSH", Subjects: []string{"push.online.>"}, Storage: nats.MemoryStorage, MaxAge: 60 * time.Second, Retention: nats.LimitsPolicy, MaxMsgSize: 256 * 1024, MaxBytes: 128 * mb},
	{Name: "AGENT_PUSH", Subjects: []string{"push.agent.*"}, Storage: nats.FileStorage, MaxAge: 7 * 24 * time.Hour, Retention: nats.InterestPolicy, MaxMsgSize: 1 * mb},
	{Name: "OFFLINE_PUSH", Subjects: []string{"push.offline.>"}, Storage: nats.FileStorage, MaxAge: 24 * time.Hour, Retention: nats.WorkQueuePolicy, MaxMsgSize: 256 * 1024, MaxBytes: 512 * mb},
}

// EnsureStreams creates or updates all JetStream streams at startup.
// This is the single source of truth for stream configuration.
//
// NATS does not allow changing Retention or Storage on an existing
// stream. When denyRecreate is false and a mismatch is detected, the
// old stream is deleted and recreated. Otherwise, an error is
// returned so operators can handle the migration manually.
func EnsureStreams(js nats.JetStreamContext, denyRecreate bool) error {
	for _, s := range Streams {
		desired := &nats.StreamConfig{
			Name:       s.Name,
			Subjects:   s.Subjects,
			Storage:    s.Storage,
			MaxAge:     s.MaxAge,
			Retention:  s.Retention,
			MaxMsgSize: s.MaxMsgSize,
			MaxBytes:   s.MaxBytes,
		}

		existing, err := js.StreamInfo(s.Name)
		if err != nil && !errors.Is(err, nats.ErrStreamNotFound) {
			return fmt.Errorf("inspect stream %s: %w", s.Name, err)
		}
		if existing != nil {
			// Re-adding the same stream can reserve its entire memory quota twice.
			if s.matches(existing.Config) {
				continue
			}
			needsRecreate := !s.sameLayout(existing.Config)
			if needsRecreate {
				if denyRecreate {
					return fmt.Errorf("stream %s requires recreation (retention: %s→%s, storage: %s→%s, subjects: %v→%v) but DenyStreamRecreate is set",
						s.Name,
						existing.Config.Retention, s.Retention,
						existing.Config.Storage, s.Storage,
						existing.Config.Subjects, s.Subjects,
					)
				}
				kxlog.Info("recreating stream (immutable config changed)",
					zap.String("stream", s.Name),
					zap.String("old_retention", existing.Config.Retention.String()),
					zap.String("new_retention", s.Retention.String()),
					zap.Strings("old_subjects", existing.Config.Subjects),
					zap.Strings("new_subjects", s.Subjects),
				)
				if err := js.DeleteStream(s.Name); err != nil {
					return fmt.Errorf("delete stream %s for recreation: %w", s.Name, err)
				}
			}
		}

		if _, err := js.AddStream(desired); err != nil {
			// A sibling process may have completed the same creation concurrently.
			if s.awaitCreation(js) {
				continue
			}
			return fmt.Errorf("ensure stream %s: %w", s.Name, err)
		}
	}
	return nil
}

type streamInspector interface {
	StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error)
}

// JetStream can reserve memory for a concurrent creation before exposing the
// stream to readers. Only poll metadata here. Retrying a write may reserve
// the same memory twice or overwrite a conflicting configuration.
func (s StreamConfig) awaitCreation(js streamInspector) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for delay := 20 * time.Millisecond; ; delay = min(2*delay, 250*time.Millisecond) {
		info, err := js.StreamInfo(s.Name, nats.Context(ctx))
		if err == nil {
			return info != nil && info.Config.Name == s.Name && s.matches(info.Config)
		}
		if !errors.Is(err, nats.ErrStreamNotFound) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
	}
}

func (s StreamConfig) sameLayout(c nats.StreamConfig) bool {
	return c.Retention == s.Retention && c.Storage == s.Storage && subjectsEqual(c.Subjects, s.Subjects)
}

func (s StreamConfig) matches(c nats.StreamConfig) bool {
	// JetStream normalizes an unlimited byte count to -1.
	return s.sameLayout(c) && c.MaxAge == s.MaxAge && c.MaxMsgSize == s.MaxMsgSize && (c.MaxBytes == s.MaxBytes || (s.MaxBytes == 0 && c.MaxBytes == -1))
}

// subjectsEqual reports whether two subject lists are identical
// (order-sensitive, since NATS subject order matters for routing).
func subjectsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
