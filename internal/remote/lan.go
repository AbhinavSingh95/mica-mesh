package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LANCertificate gives each Controller start its own server key. Agents
// trust the issuer from their invitation only for this Controller.
func (a *Authority) LANCertificate(ip net.IP) (tls.Certificate, error) {
	now := time.Now()
	if now.Before(a.cert.NotBefore) || !now.Before(a.cert.NotAfter) {
		return tls.Certificate{}, errors.New("LAN identity expired or not yet valid. Check the Controller clock")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf := &x509.Certificate{
		NotBefore: now.Add(-time.Minute), NotAfter: a.cert.NotAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{ip},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, a.cert, pub, a.key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, nil
}

type lanInvitation struct {
	Controller string
	Token      string
	Issuer     []byte
}

func lanRoots(der []byte, host string) (*x509.CertPool, error) {
	cert, err := x509.ParseCertificate(der)
	ip := net.ParseIP(host)
	if err != nil || !cert.IsCA || ip.To4() == nil || !(ip.IsPrivate() || ip.IsLoopback()) {
		return nil, errors.New("invalid private LAN identity. Ask for a new invitation")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return roots, nil
}

// InviteLAN writes a single-use invitation in the private Controller directory.
// Only the file path is suitable for display.
func (a *Authority) InviteLAN(address string) (string, error) {
	// Keep shareable files separate from the issuer private key.
	if err := privateDir(filepath.Join(a.dir, "Invitations")); err != nil {
		return "", err
	}
	token, id, err := Invite(a.dir)
	if err != nil {
		return "", err
	}
	path := a.invitationPath(id)
	data, err := json.Marshal(lanInvitation{"https://" + address, token, a.cert.Raw})
	if err == nil {
		err = publish(path, data, false)
	}
	if err != nil {
		return "", errors.Join(err, Revoke(a.dir, id))
	}
	return path, nil
}

func (a *Authority) invitationPath(id string) string {
	return filepath.Join(a.dir, "Invitations", "invite-"+id+".mica")
}

func (a *Authority) removeInvitation(id string) error {
	err := os.Remove(a.invitationPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Access reports the invitations and paired devices the owner can revoke.
// Pending invitations never expose their token. IDs stay stable across restarts.
type Access struct {
	ID, Model  string
	Invitation string
	Expires    time.Time
}

// Access drops obsolete invitation files when the owner checks pairings.
func (a *Authority) Access() ([]Access, error) {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return nil, err
	}
	var list []Access
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), "agent-")
		if !ok || len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
			continue
		}
		record, err := readRecord(filepath.Join(a.dir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		item := Access{ID: id}
		fields := strings.Fields(string(record))
		switch {
		case len(fields) == 1:
			expiry, err := strconv.ParseInt(fields[0], 10, 64)
			if err != nil {
				return nil, errors.New("unreadable invitation expiry. Check the private LAN directory")
			}
			if time.Now().Unix() >= expiry {
				if err := a.removeInvitation(id); err != nil {
					return nil, err
				}
				continue
			}
			item.Invitation = a.invitationPath(id)
			item.Expires = time.Unix(expiry, 0)
		case len(fields) >= 2 && fields[0] == "issued":
			if err := a.removeInvitation(id); err != nil {
				return nil, err
			}
			if len(fields) == 3 {
				item.Model = fields[2]
			}
		default:
			continue
		}
		list = append(list, item)
	}
	return list, nil
}

// Revoke withdraws an invitation or disconnects the paired Agent.
func (a *Authority) Revoke(id string) error {
	if err := Revoke(a.dir, id); err != nil {
		return err
	}
	return a.removeInvitation(id)
}
