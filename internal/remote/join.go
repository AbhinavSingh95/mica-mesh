package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const EnrolPath = "/mesh/enrol"

type enrolResponse struct {
	Certificate []byte `json:"certificate"`
	Port        int    `json:"port"`
}

func (a *Authority) EnrolHandler(port int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if scheme != "Join" || len(token) > 128 || token == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		cert, err := a.redeem(token, body)
		if errors.Is(err, errInvitation) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(enrolResponse{cert, port}) // The identity is committed even when the peer disconnects.
	})
}

// Origin accepts an HTTPS origin only. Errors omit the input, which may contain a token.
func Origin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("supply the public HTTPS origin for this Controller")
	}
	return u, nil
}

type agentFile struct {
	Address string
	PEM     []byte
}

const AgentFile = "remote-agent.json"

// EnrolFile reads the private invitation supplied by the owner. A malformed
// path or file cannot cause the secret to appear in a diagnostic.
func EnrolFile(ctx context.Context, path, dir string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return errors.New("cannot open the invitation file. Check its path")
	}
	info, err := f.Stat()
	var data []byte
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("select a regular invitation file")
	}
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(f, 2049))
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if len(data) > 2048 {
		return errors.New("invitation exceeds 2 KiB")
	}
	return Enrol(ctx, string(data), dir)
}

// Enrol verifies the Controller with the system trust store before sending the
// token. It persists one complete credential and never starts a session.
func Enrol(ctx context.Context, invitation, dir string) error {
	origin, token, ok := strings.Cut(strings.TrimSpace(invitation), "#")
	u, err := Origin(origin)
	if err != nil || !ok || token == "" || len(token) > 128 {
		return errors.New("use the invitation issued by the Controller")
	}
	if err := privateDir(dir); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, priv)
	if err != nil {
		return err
	}
	u.Path = EnrolPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(csr))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Join "+token)
	req.Header.Set("Content-Type", "application/pkcs10")
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to the Controller. Check its hostname and HTTPS certificate: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		return fmt.Errorf("Controller returned HTTP %d. Request a fresh invitation", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 8193))
	if err != nil {
		return err
	}
	var result enrolResponse
	if len(data) > 8192 || json.Unmarshal(data, &result) != nil || result.Port < 1 || result.Port > 65535 {
		return errors.New("invalid Controller enrolment response")
	}
	cert, err := x509.ParseCertificate(result.Certificate)
	if err != nil || !pub.Equal(cert.PublicKey) {
		return errors.New("issued certificate does not match the Agent key")
	}
	bundle, err := keyPairPEM(result.Certificate, priv)
	if err != nil {
		return err
	}
	data, err = json.Marshal(agentFile{net.JoinHostPort(u.Hostname(), strconv.Itoa(result.Port)), bundle})
	if err != nil {
		return err
	}
	return publish(filepath.Join(dir, AgentFile), data, true)
}

// AgentIdentity loads only at explicit remote start. The server uses the same
// public DNS name as the trusted HTTPS enrolment endpoint.
func AgentIdentity(dir string) (string, *tls.Config, error) {
	data, err := readRecord(filepath.Join(dir, AgentFile))
	if err != nil {
		return "", nil, fmt.Errorf("read Agent identity: %w. Enrol this Mac first", err)
	}
	var saved agentFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return "", nil, errors.New("invalid Agent credential. Enrol this Mac again")
	}
	host, _, err := net.SplitHostPort(saved.Address)
	if err != nil || host == "" {
		return "", nil, errors.New("invalid saved Controller address. Enrol this Mac again")
	}
	pair, err := tls.X509KeyPair(saved.PEM, saved.PEM)
	if err != nil {
		return "", nil, errors.New("invalid Agent key pair. Enrol this Mac again")
	}
	return saved.Address, &tls.Config{MinVersion: tls.VersionTLS13, ServerName: host, Certificates: []tls.Certificate{pair}}, nil
}
