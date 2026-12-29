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
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("supply the public HTTPS origin for this Controller")
	}
	if strings.HasSuffix(u.Host, ":") || u.Port() != "" && !validPort(u.Port()) {
		return nil, errors.New("supply a Controller port from 1 to 65535")
	}
	return u, nil
}

func validPort(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
}

type agentFile struct {
	Address   string
	APIPort   string // Empty for credentials saved before we recorded the HTTPS port.
	PEM       []byte
	LANIssuer []byte `json:",omitempty"`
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

// Enrol verifies the Controller before sending the token. A LAN invitation
// carries its own trust root. Public origins use the system trust store.
func Enrol(ctx context.Context, invitation, dir string) error {
	origin, token, ok := strings.Cut(strings.TrimSpace(invitation), "#")
	var lan lanInvitation
	private := strings.HasPrefix(origin, "{")
	if private {
		if json.Unmarshal([]byte(strings.TrimSpace(invitation)), &lan) != nil {
			return errors.New("invalid private LAN invitation. Ask for a new file")
		}
		origin, token, ok = lan.Controller, lan.Token, true
	}
	u, err := Origin(origin)
	if err != nil || !ok || token == "" || len(token) > 128 || strings.ContainsAny(token, "#\r\n") {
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
	if private {
		roots, err := lanRoots(lan.Issuer, u.Hostname())
		if err != nil {
			return err
		}
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}}
		defer transport.CloseIdleConnections()
		client.Transport = transport
	}
	response, err := client.Do(req)
	if err != nil {
		if private {
			return errors.New("could not verify the private Controller. Check the network, clock and invitation file")
		}
		return fmt.Errorf("connect to the Controller. Check its hostname and HTTPS certificate: %w", err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusCreated:
	case http.StatusUnauthorized:
		return errors.New("the invitation is invalid, expired or already used. Ask the owner for a new one")
	default:
		return fmt.Errorf("Controller returned HTTP %d. Ask the owner to check the Controller", response.StatusCode)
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
	if err := checkAgentCertificate(cert); err != nil {
		return err
	}
	if private {
		issuer, err := x509.ParseCertificate(lan.Issuer)
		if err != nil || cert.CheckSignatureFrom(issuer) != nil {
			return errors.New("Agent credential does not match this invitation")
		}
	}
	bundle, err := keyPairPEM(result.Certificate, priv)
	if err != nil {
		return err
	}
	saved := agentFile{Address: net.JoinHostPort(u.Hostname(), strconv.Itoa(result.Port)), APIPort: u.Port(), PEM: bundle}
	if private {
		saved.LANIssuer = lan.Issuer
		saved.APIPort = ""
	} else if saved.APIPort == "" {
		saved.APIPort = "443"
	}
	data, err = json.Marshal(saved)
	if err != nil {
		return err
	}
	return publish(filepath.Join(dir, AgentFile), data, true)
}

// AgentInfo is safe to display. Only the session owner needs the key pair.
type AgentInfo struct {
	Address, APIBaseURL, EnrolmentID string
	ExpiresAt                        time.Time
	PrivateLAN                       bool
}

func checkAgentCertificate(cert *x509.Certificate) error {
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("Agent certificate is outside its validity period. Check this Mac’s clock or enrol again")
	}
	return nil
}

// AgentIdentity checks the saved credential locally. Only a successful
// session can confirm that the Controller still accepts this Agent.
func AgentIdentity(dir string) (AgentInfo, *tls.Config, error) {
	data, err := readRecord(filepath.Join(dir, AgentFile))
	if errors.Is(err, os.ErrNotExist) {
		return AgentInfo{}, nil, fmt.Errorf("no saved Agent credential. Use /enrol with an invitation file: %w", err)
	}
	if err != nil {
		return AgentInfo{}, nil, fmt.Errorf("read Agent identity: %w. Check file permissions", err)
	}
	var saved agentFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return AgentInfo{}, nil, errors.New("invalid Agent credential. Enrol this Mac again")
	}
	target, err := Origin("https://" + saved.Address)
	if err != nil || target.Host != saved.Address || target.Port() == "" || saved.APIPort != "" && !validPort(saved.APIPort) {
		return AgentInfo{}, nil, errors.New("invalid saved Controller address. Enrol this Mac again")
	}
	pair, err := tls.X509KeyPair(saved.PEM, saved.PEM)
	if err != nil {
		return AgentInfo{}, nil, errors.New("invalid Agent key pair. Enrol this Mac again")
	}
	if pair.Leaf == nil {
		pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return AgentInfo{}, nil, err
		}
	}
	if err := checkAgentCertificate(pair.Leaf); err != nil {
		return AgentInfo{}, nil, err
	}
	info := AgentInfo{Address: saved.Address, EnrolmentID: pair.Leaf.Subject.CommonName, ExpiresAt: pair.Leaf.NotAfter}
	var roots *x509.CertPool
	if saved.LANIssuer != nil {
		roots, err = lanRoots(saved.LANIssuer, target.Hostname())
		if err != nil {
			return AgentInfo{}, nil, err
		}
		info.PrivateLAN = true
	} else if saved.APIPort != "" {
		info.APIBaseURL = "https://" + net.JoinHostPort(target.Hostname(), saved.APIPort) + "/v1"
	}
	return info, &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: target.Hostname(), Certificates: []tls.Certificate{pair}}, nil
}
