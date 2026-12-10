package bootstrap

import (
	"crypto/ed25519"
	"crypto/rand"
	"golang.org/x/crypto/ssh"
	"strings"
	"testing"
)

func TestPersonalOperatorRequiresIndependentKeyMatchAndEffectiveMFA(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	fp := ssh.FingerprintSHA256(key)
	clean, err := OperatorKey([]byte(raw+" private-comment"), fp)
	if err != nil || clean != "restrict,pty "+raw+"\n" {
		t.Fatal("key normalization")
	}
	for _, bad := range []string{"", raw + "\n" + raw, "command=\"other\" " + raw, "# header\n" + raw, "-----BEGIN PRIVATE KEY-----"} {
		if _, e := OperatorKey([]byte(bad), fp); e == nil {
			t.Fatal("accepted ambiguous key")
		}
	}
	if _, e := OperatorKey([]byte(raw), fp+"a"); e == nil {
		t.Fatal("accepted wrong fingerprint")
	}
	for _, bad := range []string{"root", "", "a b", "a\nMatch all", "-admin", "../name"} {
		if _, e := OperatorPlan(bad); e == nil {
			t.Fatal("unsafe name")
		}
	}
	plan, err := OperatorPlan("operator")
	if err != nil {
		t.Fatal(err)
	}
	cfg := "usepam yes\nstrictmodes yes\npermitemptypasswords no\n" + plan
	if e := CheckOperator("operator", cfg); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{cfg + "UsePAM yes\n", strings.Replace(cfg, "publickey,keyboard-interactive:pam", "publickey publickey,keyboard-interactive:pam", 1), strings.Replace(cfg, "DisableForwarding yes", "DisableForwarding no", 1), strings.Replace(cfg, "usepam yes", "usepam no", 1)} {
		if CheckOperator("operator", bad) == nil {
			t.Fatal("unsafe effective config")
		}
	}
	if CheckOperator("another", cfg) == nil {
		t.Fatal("wrong account key file accepted")
	}
}
