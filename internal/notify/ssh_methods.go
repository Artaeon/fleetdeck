package notify

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// OpenSSH logs Partial at verbose level. A final PAM line alone does not
// identify the earlier method or the specific PAM module that succeeded.
var sshAuthLine = regexp.MustCompile(`^(Partial|Accepted) (publickey|keyboard-interactive/pam|password) for ([^[:space:]]{1,100}) from ([^[:space:]]{1,200}) port ([0-9]{1,5}) ssh2(:|$)`)
var bootID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func sshMethod(e JournalEntry, partial map[string]int64) string {
	if e.UID != "0" || (e.Identifier != "sshd" && e.Identifier != "sshd-session" && e.Identifier != "sshd-auth") {
		return ""
	}
	if strings.HasPrefix(e.Message, "Accepted ") {
		if _, _, _, _, ok := finalLogin(e.Message); !ok {
			return ""
		}
	}
	m := sshAuthLine.FindStringSubmatch(e.Message)
	if m == nil {
		if strings.HasPrefix(e.Message, "Accepted ") {
			return "other"
		}
		return ""
	}
	at, err := strconv.ParseInt(e.Realtime, 10, 64)
	pid, pidErr := strconv.Atoi(e.PID)
	trusted := err == nil && at > 0 && at <= time.Now().Add(30*time.Second).UnixMicro() && pidErr == nil && pid > 0 && bootID.MatchString(e.Boot)
	const window = int64(5 * time.Minute / time.Microsecond)
	var key string
	if trusted {
		// Only an opaque correlation key and timestamp enter the private checkpoint.
		key = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{e.Boot, e.PID, m[3], m[4], m[5]}, "\x00"))))
		for id, t := range partial {
			if at-t > window {
				delete(partial, id)
			}
		}
	}
	if m[1] == "Partial" {
		if m[2] == "publickey" && trusted && len(partial) < 256 {
			partial[key] = at
		}
		return ""
	}
	previous, ok := partial[key]
	delete(partial, key)
	switch m[2] {
	case "keyboard-interactive/pam":
		if trusted && ok && at >= previous && at-previous <= window {
			return "chain"
		}
		return "pam"
	case "publickey":
		return "key"
	case "password":
		return "password"
	}
	return "other"
}
