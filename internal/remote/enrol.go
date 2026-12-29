package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var errInvitation = errors.New("invalid, expired or spent invitation")

// Authority issues Agent certificates. The owner can revoke a credential by
// removing its private enrolment record, including while the Controller runs.
type Authority struct {
	dir  string
	cert *x509.Certificate
	key  ed25519.PrivateKey
}

func OpenAuthority(dir string) (*Authority, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "issuer.pem")
	data, err := readRecord(path)
	if errors.Is(err, os.ErrNotExist) {
		now := time.Now()
		template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Mica Mesh Agent issuer"}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
		if err != nil {
			return nil, err
		}
		bundle, err := keyPairPEM(der, key)
		if err != nil {
			return nil, err
		}
		if err := publish(path, bundle, false); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		data, err = readRecord(path)
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(data, data)
	if err != nil {
		return nil, fmt.Errorf("load Agent issuer: %w", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	key, ok := pair.PrivateKey.(ed25519.PrivateKey)
	if !ok || !cert.IsCA {
		return nil, errors.New("invalid Agent issuer")
	}
	return &Authority{dir: dir, cert: cert, key: key}, nil
}

func keyPairPEM(cert []byte, key ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	out := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	return append(out, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...), nil
}

func invitationID(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:16])
}

// Invite creates a ten-minute single-use token. The ID also lets the owner
// withdraw a pending invitation or revoke the certificate it issued.
func Invite(dir string) (token, id string, err error) {
	if err = privateDir(dir); err != nil {
		return
	}
	token = rand.Text()
	id = invitationID(token)
	expiry := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
	err = publish(filepath.Join(dir, "agent-"+id), []byte(expiry), false)
	return
}

func Revoke(dir, id string) error {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 {
		return errors.New("supply the enrolled Agent ID from the invitation")
	}
	return withLock(dir, func() error {
		if err := os.Remove(filepath.Join(dir, "agent-"+id)); err != nil {
			return err
		}
		return syncDirectory(dir)
	})
}

// Local owner commands and the HTTPS server share this lock only while they
// change a single enrolment. Network reads and writes happen outside it.
func withLock(dir string, update func() error) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	// This lock also covers separate owner CLI processes. Allow short local
	// writes to finish, even when two different Agents enrol at once.
	until := time.Now().Add(time.Second)
	for {
		err = unix.Flock(int(d.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(until) {
			return errors.Join(fmt.Errorf("lock enrolment store: %w", err), d.Close())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.Join(update(), d.Close())
}

func (a *Authority) redeem(token string, csrDER []byte) ([]byte, error) {
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil || csr.CheckSignature() != nil {
		return nil, errInvitation
	}
	pub, ok := csr.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, errInvitation
	}
	id := invitationID(token)
	path := filepath.Join(a.dir, "agent-"+id)
	var der []byte
	err = withLock(a.dir, func() error {
		record, err := readRecord(path)
		if errors.Is(err, os.ErrNotExist) {
			return errInvitation
		}
		if err != nil {
			return err
		}
		expiry, err := strconv.ParseInt(string(record), 10, 64)
		now := time.Now()
		if err != nil || now.Unix() >= expiry {
			return errInvitation
		}
		serial, _ := new(big.Int).SetString(id, 16)
		cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: id}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		der, err = x509.CreateCertificate(rand.Reader, cert, a.cert, pub, a.key)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(der)
		return publish(path, []byte("issued "+hex.EncodeToString(digest[:])), true)
	})
	return der, err
}

// Active also checks owner revocation during an established Agent session.
func (a *Authority) Active(cert *x509.Certificate) bool {
	id := cert.Subject.CommonName
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" || time.Now().After(cert.NotAfter) {
		return false
	}
	record, err := readRecord(filepath.Join(a.dir, "agent-"+id))
	digest := sha256.Sum256(cert.Raw)
	fields := strings.Fields(string(record))
	return err == nil && (len(fields) == 2 || len(fields) == 3) && fields[0] == "issued" && fields[1] == hex.EncodeToString(digest[:])
}

// SessionTLS uses the Controller identity and also requires an active Agent certificate.
func (a *Authority) SessionTLS(server *tls.Config) *tls.Config {
	roots := x509.NewCertPool()
	roots.AddCert(a.cert)
	sessions := server.Clone()
	sessions.MinVersion = tls.VersionTLS13
	sessions.ClientAuth = tls.RequireAndVerifyClientCert
	sessions.ClientCAs = roots
	sessions.VerifyConnection = func(state tls.ConnectionState) error {
		if !a.Active(state.PeerCertificates[0]) {
			return errors.New("Agent credential has been revoked")
		}
		return nil
	}
	return sessions
}

// Assign records a validated release descriptor against a live enrolment.
// Preserve the last assignment across disconnects and Controller restarts.
func (a *Authority) Assign(cert *x509.Certificate, model string) error {
	return withLock(a.dir, func() error {
		if !a.Active(cert) {
			return errors.New("Agent credential revoked")
		}
		digest := sha256.Sum256(cert.Raw)
		path := filepath.Join(a.dir, "agent-"+cert.Subject.CommonName)
		return publish(path, []byte("issued "+hex.EncodeToString(digest[:])+" "+model), true)
	})
}

// HasAssignment checks a requested model when no Agent can serve it.
// The bootstrap model is known only when no enrolment has an assignment.
func (a *Authority) HasAssignment(model, bootstrap string) (bool, error) {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return false, err
	}
	assigned := false
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "agent-") {
			continue
		}
		data, err := readRecord(filepath.Join(a.dir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		fields := strings.Fields(string(data))
		if len(fields) == 3 && fields[0] == "issued" {
			if fields[2] == model {
				return true, nil
			}
			assigned = true
		}
	}
	return !assigned && model == bootstrap, nil
}
