package infra

import (
	"testing"

	"github.com/nats-io/nats.go"
)

func TestExistingStreamLimits(t *testing.T) {
	for _, s := range Streams {
		c := nats.StreamConfig{Name: s.Name, Subjects: s.Subjects, Retention: s.Retention, Storage: s.Storage, MaxAge: s.MaxAge, MaxBytes: s.MaxBytes, MaxMsgSize: s.MaxMsgSize}
		if c.MaxBytes == 0 {
			c.MaxBytes = -1
		}
		if !s.matches(c) {
			t.Errorf("%s would reserve storage again", s.Name)
		}
		c.MaxBytes++
		if c.MaxBytes == 0 {
			c.MaxBytes = 1
		}
		if s.matches(c) {
			t.Errorf("%s ignored changed byte limit", s.Name)
		}
		c.Subjects = []string{"unexpected"}
		if s.sameLayout(c) {
			t.Errorf("%s ignored changed subjects", s.Name)
		}
	}
}

type streamProbe struct {
	nats.JetStreamContext
	visibleAfter, reads, writes int
	config                      nats.StreamConfig
	readErr                     error
}

func (p *streamProbe) StreamInfo(_ string, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	p.reads++
	if p.readErr != nil {
		return nil, p.readErr
	}
	if p.reads <= p.visibleAfter {
		return nil, nats.ErrStreamNotFound
	}
	return &nats.StreamInfo{Config: p.config}, nil
}

func (p *streamProbe) AddStream(_ *nats.StreamConfig, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	p.writes++
	return nil, nats.ErrStreamNameAlreadyInUse
}

func TestConcurrentStreamCreation(t *testing.T) {
	s := StreamConfig{Name: "ONLINE_PUSH", Subjects: []string{"push.online.>"}, Storage: nats.MemoryStorage, MaxBytes: 128 * mb}
	cfg := nats.StreamConfig{Name: s.Name, Subjects: s.Subjects, Storage: s.Storage, MaxBytes: s.MaxBytes}
	p := &streamProbe{visibleAfter: 2, config: cfg}
	if !s.awaitCreation(p) || p.reads != 3 || p.writes != 0 {
		t.Fatal("delayed stream visibility was not handled by reads alone")
	}
	p.config.MaxBytes--
	if s.awaitCreation(p) {
		t.Fatal("accepted conflicting limits")
	}
	p.config = cfg
	p.config.Name = "OTHER"
	if s.awaitCreation(p) {
		t.Fatal("accepted different stream")
	}
	p = &streamProbe{readErr: nats.ErrTimeout}
	if err := EnsureStreams(p, true); err == nil || p.writes != 0 || p.reads != 1 {
		t.Fatal("failed inspection must not trigger stream creation")
	}
}
