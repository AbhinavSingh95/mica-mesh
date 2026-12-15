package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSavedAgentCredentialWithoutAPIPort(t *testing.T) {
	dir := t.TempDir()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert := &x509.Certificate{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	for _, expired := range []bool{false, true} {
		if expired {
			cert.NotAfter = now.Add(-time.Minute)
		}
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := keyPairPEM(der, key)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"Address": "mesh.example.org:5443", "PEM": pair})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, AgentFile), data, 0600); err != nil {
			t.Fatal(err)
		}
		info, identity, err := AgentIdentity(dir)
		if expired {
			if err == nil || identity != nil {
				t.Error("accepted an expired credential")
			}
		} else if err != nil || info.Address != "mesh.example.org:5443" || info.APIBaseURL != "" || identity.ServerName != "mesh.example.org" {
			t.Fatalf("old credential: %+v, %v", info, err)
		}
	}
}

func TestInvitationRejectsInvalidPortsAndFragments(t *testing.T) {
	for _, suffix := range []string{":", ":0", ":65536", "#", "#token"} {
		if _, err := Origin("https://mesh.example.org" + suffix); err == nil {
			t.Errorf("accepted an invitation origin ending in %q", suffix)
		}
	}
}

func TestInvitationExpiryReuseAndRevocation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "controller")
	issuer, err := OpenAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	expired, pendingID, err := Invite(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-"+pendingID), []byte("0"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.redeem(expired, csr); !errors.Is(err, errInvitation) {
		t.Fatalf("expired invitation: %v", err)
	}
	token, id, err := Invite(dir)
	if err != nil {
		t.Fatal(err)
	}
	badProof := append([]byte(nil), csr...)
	badProof[len(badProof)-1] ^= 1
	if _, err := issuer.redeem(token, badProof); !errors.Is(err, errInvitation) {
		t.Fatalf("invalid signature: %v", err)
	}

	var group sync.WaitGroup
	results := make(chan []byte, 2)
	start := make(chan struct{})
	for range 2 {
		group.Go(func() {
			<-start
			if der, err := issuer.redeem(token, csr); err == nil {
				results <- der
			}
		})
	}
	close(start)
	group.Wait()
	if len(results) != 1 {
		t.Fatalf("%d successful enrolments", len(results))
	}
	cert, err := x509.ParseCertificate(<-results)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !restarted.Active(cert) || cert.CheckSignatureFrom(restarted.cert) != nil {
		t.Fatal("lost enrolled identity at restart")
	}
	if err := Revoke(dir, id); err != nil {
		t.Fatal(err)
	}
	if issuer.Active(cert) {
		t.Fatal("revoked credential remains active")
	}
	if _, err := issuer.redeem(token, csr); !errors.Is(err, errInvitation) {
		t.Fatalf("revoked invitation: %v", err)
	}
}

func TestUntrustedControllerReceivesNoInvitation(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "mac")
	if err := Enrol(context.Background(), server.URL+"#test-token", dir); err == nil {
		t.Fatal("untrusted Controller accepted")
	}
	if requests.Load() != 0 {
		t.Fatal("sent an HTTP request to an untrusted Controller")
	}
	if _, err := os.Stat(filepath.Join(dir, AgentFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected local credential: %v", err)
	}
}
