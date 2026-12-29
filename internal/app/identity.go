package app

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"
)

// Both public listeners use the same last valid certificate. The first
// handshake after the interval checks the files installed by the operator.
// A partially written renewal cannot replace a working pair.
type serverIdentity struct {
	dir    string
	mu     sync.Mutex
	pair   *tls.Certificate
	next   time.Time
	warned bool
}

func (s *serverIdentity) current(now time.Time) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !now.Before(s.next) {
		s.next = now.Add(5 * time.Minute)
		pair, err := tls.LoadX509KeyPair(filepath.Join(s.dir, "server.crt"), filepath.Join(s.dir, "server.key"))
		if err == nil && pair.Leaf == nil {
			pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		}
		if err == nil && (now.Before(pair.Leaf.NotBefore) || !now.Before(pair.Leaf.NotAfter)) {
			err = errors.New("certificate is outside its validity period")
		}
		if err != nil {
			if s.pair == nil {
				return nil, fmt.Errorf("load HTTPS identity: %w. Check server.crt, server.key and the Controller clock", err)
			}
			slog.Warn("cannot reload HTTPS identity. Check server.crt and server.key", "expires", s.pair.Leaf.NotAfter)
		} else {
			if s.pair == nil || !s.pair.Leaf.Equal(pair.Leaf) {
				s.warned = false
			}
			if !s.warned && pair.Leaf.NotAfter.Sub(now) < 24*time.Hour {
				s.warned = true
				slog.Warn("HTTPS certificate expires soon. Check renewal", "expires", pair.Leaf.NotAfter)
			}
			s.pair = &pair
		}
	}
	if s.pair == nil || now.Before(s.pair.Leaf.NotBefore) || !now.Before(s.pair.Leaf.NotAfter) {
		return nil, errors.New("no valid HTTPS certificate. Check renewal and the Controller clock")
	}
	return s.pair, nil
}

func (s *serverIdentity) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return s.current(time.Now())
}
