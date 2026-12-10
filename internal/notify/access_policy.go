package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// AccessPolicy describes the evidence used for operator-facing wording. It cannot grant access,
// acknowledge events, change severity for rejected attempts, or silence a notification.
type AccessPolicy struct {
	Language string          `json:"language"`
	Timezone string          `json:"timezone"`
	Profiles []AccessProfile `json:"profiles"`
	location *time.Location
}
type AccessProfile struct {
	Account     string   `json:"account"`
	Fingerprint string   `json:"fingerprint"`
	Purpose     string   `json:"purpose"`
	Sources     []string `json:"sources"`
	sources     []netip.Prefix
}

var accountName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var keyHash = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
var finalAuth = regexp.MustCompile(`^Accepted ([a-zA-Z0-9_/@.-]{1,60}) for ([^[:space:]]{1,100}) from ([0-9a-fA-F:.]{2,45}) port ([0-9]{1,5}) ssh2(?:: (.{1,256}))?$`)

func parseAccessPolicy(data []byte) (*AccessPolicy, error) {
	var p AccessPolicy
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > 32*1024 || dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || (p.Language != "en" && p.Language != "de") || p.Timezone == "" || len(p.Profiles) > 64 {
		return nil, errors.New("invalid host notification policy")
	}
	loc, e := time.LoadLocation(p.Timezone)
	if e != nil || p.Timezone == "Local" {
		return nil, errors.New("invalid host notification timezone")
	}
	p.location = loc
	seen := map[string]bool{}
	for i := range p.Profiles {
		a := &p.Profiles[i]
		key := a.Account + " " + a.Fingerprint
		if seen[key] || !accountName.MatchString(a.Account) || !keyHash.MatchString(a.Fingerprint) || (a.Purpose != "monitoring" && a.Purpose != "backup") || len(a.Sources) < 1 || len(a.Sources) > 32 {
			return nil, errors.New("invalid or duplicate host notification profile")
		}
		seen[key] = true
		for _, s := range a.Sources {
			ip, e := netip.ParseAddr(s)
			if e != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
				return nil, errors.New("notification profile requires exact source addresses")
			}
			ip = ip.Unmap()
			a.sources = append(a.sources, netip.PrefixFrom(ip, ip.BitLen()))
		}
	}
	return &p, nil
}

// Require a root-owned, non-writable policy and ancestry. The daemon needs read access only.
func LoadAccessPolicy(path string) (*AccessPolicy, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("notification policy needs an absolute canonical path")
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return nil, errors.New("untrusted notification policy directory")
		}
		if dir == "/" {
			break
		}
	}
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, errors.New("cannot open host notification policy")
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Uid != 0 || st.Mode().Perm()&0022 != 0 || st.Size() > 32768 {
		return nil, errors.New("untrusted notification policy file")
	}
	data, e := io.ReadAll(io.LimitReader(f, 32769))
	if e != nil {
		return nil, errors.New("unreadable host notification policy")
	}
	return parseAccessPolicy(data)
}
func finalLogin(msg string) (method, user string, ip netip.Addr, fp string, ok bool) {
	m := finalAuth.FindStringSubmatch(msg)
	if m == nil {
		return
	}
	addr, e := netip.ParseAddr(m[3])
	port, pe := strconv.ParseUint(m[4], 10, 16)
	if e != nil || pe != nil || port == 0 {
		return
	}
	method, user, ip, ok = m[1], m[2], addr.Unmap(), true
	words := strings.Fields(m[5])
	if method == "publickey" && len(words) == 2 && keyHash.MatchString(words[1]) {
		fp = words[1]
	}
	return
}
func (p *AccessPolicy) role(e JournalEntry) string {
	method, user, ip, fp, ok := finalLogin(e.Message)
	if !ok {
		return "unknown"
	}
	if user == "root" {
		return "root"
	}
	if method == "password" {
		return "password"
	}
	if method == "keyboard-interactive/pam" {
		return "interactive"
	}
	if fp != "" && p != nil {
		for _, a := range p.Profiles {
			if a.Account == user && a.Fingerprint == fp {
				for _, src := range a.sources {
					if src.Contains(ip) {
						return a.Purpose
					}
				}
				return "changed"
			}
		}
	}
	return "unassigned"
}
