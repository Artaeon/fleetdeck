package bootstrap

import (
	"bytes"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

func OperatorKey(raw []byte, expected string) (string, error) {
	line := bytes.TrimSpace(raw)
	if len(line) > 8192 || bytes.ContainsAny(line, "\r\n\x00") || !bytes.HasPrefix(line, []byte("ssh-ed25519 ")) {
		return "", fmt.Errorf("supply exactly one Ed25519 public key")
	}
	key, _, opts, rest, err := ssh.ParseAuthorizedKey(line)
	if err != nil || len(opts) != 0 || len(rest) != 0 || key.Type() != ssh.KeyAlgoED25519 || ssh.FingerprintSHA256(key) != expected {
		return "", fmt.Errorf("invalid public key or independently confirmed fingerprint mismatch")
	}
	// Allow interactive terminals, but no agent, port, user rc or X11 forwarding.
	return "restrict,pty " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) + "\n", nil
}

type setting struct{ name, value string }

func operatorRules(user string) ([]setting, error) {
	if !adminName.MatchString(user) || user == "root" {
		return nil, fmt.Errorf("expected a personal non-root account")
	}
	return []setting{
		{"PubkeyAuthentication", "yes"}, {"PasswordAuthentication", "no"}, {"KbdInteractiveAuthentication", "yes"},
		{"AuthenticationMethods", "publickey,keyboard-interactive:pam"},
		{"AuthorizedKeysFile", "/etc/fleetdeck/operators/" + user + ".pub"},
		{"AuthorizedKeysCommand", "none"}, {"TrustedUserCAKeys", "none"},
		{"DisableForwarding", "yes"}, {"PermitUserRC", "no"}, {"PermitTTY", "yes"},
	}, nil
}
func OperatorPlan(user string) (string, error) {
	rules, err := operatorRules(user)
	if err != nil {
		return "", err
	}
	out := "# Review in the target SSH configuration. Verify PAM independently.\nMatch User " + user + "\n"
	for _, s := range rules {
		out += "    " + s.name + " " + s.value + "\n"
	}
	return out + "Match all\n", nil
}

// Check the effective configuration, not the file an operator intended to load.
// PAM itself, account authorization, key ownership and a real second login
// must be verified separately before granting any privilege.
func CheckOperator(user, raw string) error {
	rules, err := operatorRules(user)
	if err != nil {
		return err
	}
	rules = append(rules, setting{"UsePAM", "yes"}, setting{"StrictModes", "yes"}, setting{"PermitEmptyPasswords", "no"})
	actual := map[string][]string{}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok {
			k = strings.ToLower(k)
			actual[k] = append(actual[k], strings.TrimSpace(v))
		}
	}
	for _, s := range rules {
		v := actual[strings.ToLower(s.name)]
		if len(v) != 1 || v[0] != s.value {
			return fmt.Errorf("effective SSH rule %s is missing, ambiguous or unsafe", s.name)
		}
	}
	return nil
}
