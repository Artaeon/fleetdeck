package config

import (
	"bytes"
	"fmt"

	"golang.org/x/crypto/ssh"
)

type RestoreApprovalPolicy struct {
	HostID  string            `toml:"host_id"`
	Signers map[string]string `toml:"signers"`
}

// Keys are enrolled independently by the host administrator, one person per alias.
func (p RestoreApprovalPolicy) Enrolled() (map[string]string, error) {
	if !releaseIdentifierPattern.MatchString(p.HostID) || len(p.Signers) < 2 || len(p.Signers) > 64 {
		return nil, fmt.Errorf("restore approval requires a host ID and 2–64 distinct security-key owners")
	}
	credentials := make(map[string]bool)
	enrolled := make(map[string]string, len(p.Signers))
	for name, text := range p.Signers {
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(text))
		if !releaseIdentifierPattern.MatchString(name) || err != nil || len(options) > 0 || len(bytes.TrimSpace(rest)) != 0 || (key.Type() != ssh.KeyAlgoSKED25519 && key.Type() != ssh.KeyAlgoSKECDSA256) {
			return nil, fmt.Errorf("restore approval requires an enrolled OpenSSH FIDO public key per owner")
		}
		fp := ssh.FingerprintSHA256(key)
		// The OpenSSH fingerprint also includes the FIDO application. Compare
		// the underlying credential independently to prevent duplicate enrollment.
		credential, err := ssh.NewPublicKey(key.(ssh.CryptoPublicKey).CryptoPublicKey())
		if err != nil {
			return nil, err
		}
		id := ssh.FingerprintSHA256(credential)
		if credentials[id] {
			return nil, fmt.Errorf("restore approval owners must have different keys")
		}
		credentials[id] = true
		enrolled[fp] = name
	}
	return enrolled, nil
}
