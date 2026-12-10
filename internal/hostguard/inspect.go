// Package hostguard compares local observations with an explicitly reviewed
// baseline. It never writes firewall rules, changes accounts or learns trust.
package hostguard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type Runner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}
type Baseline struct {
	Version int               `json:"version"`
	Docker  bool              `json:"docker"`
	Watch   []string          `json:"watch"`
	Ports   []string          `json:"ports"`
	Files   map[string]string `json:"files"`
}
type Report struct {
	Current Baseline `json:"current"`
	Opened  []string `json:"new_listeners"`
	Closed  []string `json:"missing_listeners"`
	Changed []string `json:"changed_paths"`
	Unknown []string `json:"incomplete_checks"`
	Banned  int      `json:"currently_banned"`
}

var deviceRE = regexp.MustCompile("^[A-Za-z0-9_.-]{1,32}$")
var digestRE = regexp.MustCompile("^[0-9a-f]{64}$")

func Parse(data []byte) (Baseline, error) {
	var b Baseline
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil || d.Decode(new(any)) != io.EOF || b.Version != 1 || len(b.Files) == 0 || len(b.Files) > 4096 || len(b.Ports) > 4096 || len(b.Watch) == 0 || len(b.Watch) > 64 {
		return b, fmt.Errorf("invalid reviewed host baseline")
	}
	for _, p := range b.Watch {
		if !safePath(p) || !digestRE.MatchString(b.Files[p]) {
			return b, fmt.Errorf("invalid watched root")
		}
	}
	for path, hash := range b.Files {
		if !safePath(path) || !digestRE.MatchString(hash) {
			return b, fmt.Errorf("invalid file evidence")
		}
	}
	for _, v := range b.Ports {
		proto, addr, ok := strings.Cut(v, "/")
		addr, dev, scoped := strings.Cut(addr, "@")
		ap, err := netip.ParseAddrPort(addr)
		if (scoped && !deviceRE.MatchString(dev)) || !ok || (proto != "tcp" && proto != "udp") || err != nil || ap.Port() == 0 || ap.Addr().IsLoopback() || ap.String() != addr {
			return b, fmt.Errorf("invalid listener evidence")
		}
	}
	return b, nil
}
func safePath(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p && p != "/" }

func hashTree(root string, files map[string]string) error {
	if !safePath(root) {
		return fmt.Errorf("invalid watch path")
	}
	for dir := filepath.Dir(root); dir != "/"; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("invalid parent")
		}
	}
	return filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if len(files) >= 4096 || e.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsupported file tree")
		}
		f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("ownership unavailable")
		}
		h := sha256.New()
		fmt.Fprintf(h, "%d/%d/%d\x00", stat.Uid, stat.Gid, st.Mode())
		if !st.IsDir() {
			if !st.Mode().IsRegular() || st.Size() > 2<<20 {
				return fmt.Errorf("unsupported watch file")
			}
			n, err := io.Copy(h, io.LimitReader(f, (2<<20)+1))
			if err != nil || n != st.Size() {
				return fmt.Errorf("file changed while reading")
			}
		}
		files[path] = fmt.Sprintf("%x", h.Sum(nil))
		return nil
	})
}

func addEndpoint(set map[string]bool, proto, host, port string) error {
	host, dev, scoped := strings.Cut(host, "%")
	suffix := ""
	if scoped {
		if !deviceRE.MatchString(dev) {
			return fmt.Errorf("unknown interface")
		}
		suffix = "@" + dev
	}
	ip, err := netip.ParseAddr(host)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || n == 0 || (proto != "tcp" && proto != "udp") {
		return fmt.Errorf("unknown endpoint format")
	}
	ip = ip.Unmap()
	if !ip.IsLoopback() {
		set[proto+"/"+netip.AddrPortFrom(ip, uint16(n)).String()+suffix] = true
	}
	return nil
}
func sockets(data []byte, family string, set map[string]bool) error {
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 6 || !(f[0] == "tcp" && f[1] == "LISTEN" || f[0] == "udp" && f[1] == "UNCONN") {
			return fmt.Errorf("unknown socket row")
		}
		host, port, err := net.SplitHostPort(f[4])
		if err != nil {
			return err
		}
		if host == "*" {
			host = "0.0.0.0"
			if family == "-6" {
				host = "::"
			}
		}
		if err := addEndpoint(set, f[0], host, port); err != nil {
			return err
		}
	}
	return nil
}

// Docker can publish through NAT without a listening userland proxy.
func publications(ctx context.Context, r Runner, set map[string]bool) error {
	data, err := r.Run(ctx, "docker", "ps", "--no-trunc", "--quiet")
	if err != nil {
		return err
	}
	ids := strings.Fields(string(data))
	if len(ids) > 512 {
		return fmt.Errorf("container limit")
	}
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if !digestRE.MatchString(id) {
			return fmt.Errorf("unexpected container identifier")
		}
	}
	args := append([]string{"inspect", "--type", "container", "--format", "{{json .NetworkSettings.Ports}}"}, ids...)
	data, err = r.Run(ctx, "docker", args...)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != len(ids) {
		return fmt.Errorf("partial container response")
	}
	for _, line := range lines {
		var ports map[string][]struct{ HostIp, HostPort string }
		if json.Unmarshal([]byte(line), &ports) != nil || ports == nil {
			return fmt.Errorf("unknown port data")
		}
		for k, list := range ports {
			_, proto, ok := strings.Cut(k, "/")
			if !ok {
				return fmt.Errorf("unknown mapping")
			}
			for _, v := range list {
				if err := addEndpoint(set, proto, v.HostIp, v.HostPort); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var bannedRE = regexp.MustCompile(`(?m)^[^\n]*Currently banned:[ \t]*([0-9]+)[ \t]*$`)

func Inspect(ctx context.Context, r Runner, b Baseline) Report {
	v := Report{Current: Baseline{Version: 1, Watch: b.Watch, Docker: b.Docker, Files: map[string]string{}, Ports: []string{}}, Banned: -1}
	set := map[string]bool{}
	for _, family := range []string{"-4", "-6"} {
		data, err := r.Run(ctx, "ss", "-H", "-lntu", family)
		if err != nil || sockets(data, family, set) != nil {
			v.Unknown = append(v.Unknown, "sockets"+family)
		}
	}
	if b.Docker && publications(ctx, r, set) != nil {
		v.Unknown = append(v.Unknown, "container-ports")
	}
	data, err := r.Run(ctx, "fail2ban-client", "status", "sshd")
	m := bannedRE.FindAllSubmatch(data, -1)
	if err == nil && len(m) == 1 {
		if n, e := strconv.ParseInt(string(m[0][1]), 10, 32); e == nil {
			v.Banned = int(n)
		}
	}
	if v.Banned < 0 {
		v.Unknown = append(v.Unknown, "ssh-ban-status")
	}
	for _, root := range b.Watch {
		if err := hashTree(root, v.Current.Files); err != nil {
			v.Unknown = append(v.Unknown, "watched-path")
		}
	}
	previous := map[string]bool{}
	for _, p := range b.Ports {
		previous[p] = true
		if !set[p] {
			v.Closed = append(v.Closed, p)
		}
	}
	for p := range set {
		v.Current.Ports = append(v.Current.Ports, p)
		if !previous[p] {
			v.Opened = append(v.Opened, p)
		}
	}
	for path, hash := range v.Current.Files {
		if b.Files[path] != hash {
			v.Changed = append(v.Changed, path)
		}
	}
	for path := range b.Files {
		if _, ok := v.Current.Files[path]; !ok {
			v.Changed = append(v.Changed, path)
		}
	}
	for _, s := range [][]string{v.Opened, v.Closed, v.Changed, v.Unknown, v.Current.Ports} {
		sort.Strings(s)
	}
	return v
}
