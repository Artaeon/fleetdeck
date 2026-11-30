package monitor

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// The reader can access only these counts and timestamps, separately projected
// for each destination. It never needs the private PDF or the delivery queue.
type TelegramCounts struct {
	FirstDay string    `json:"first_day,omitempty"`
	LastDay  string    `json:"last_day,omitempty"`
	AsOf     time.Time `json:"as_of"`
	Hosts    int       `json:"hosts"`
	Scanned  int       `json:"scanned"`
	Critical int       `json:"critical"`
	Warnings int       `json:"warnings"`
	Unknown  int       `json:"unknown"`
}
type TelegramView struct {
	Edition     string          `json:"edition"`
	Destination string          `json:"destination"`
	Evaluated   time.Time       `json:"evaluated"`
	AwaitingPin bool            `json:"awaiting_pin,omitempty"`
	Pending     bool            `json:"pending"`
	Pinned      time.Time       `json:"pinned,omitzero"`
	Counts      *TelegramCounts `json:"counts,omitempty"`
}

func calendarEdition(v string) bool { return v == "daily" || v == "weekly" || v == "monthly" }

func (n *TelegramCounts) Valid(asOf time.Time) bool {
	if n == nil {
		return false
	}
	if n.FirstDay != "" || n.LastDay != "" {
		first, errFirst := time.Parse(time.DateOnly, n.FirstDay)
		last, errLast := time.Parse(time.DateOnly, n.LastDay)
		if errFirst != nil || errLast != nil || last.Before(first) || last.Sub(first) > 30*24*time.Hour {
			return false
		}
	}
	return !n.AsOf.IsZero() && !n.AsOf.After(asOf) && n.Hosts > 0 && n.Hosts <= 64 && n.Scanned >= 0 && n.Scanned <= n.Hosts && n.Critical >= 0 && n.Warnings >= 0 && n.Unknown >= 0
}

func (v TelegramView) Valid() bool {
	if (v.AwaitingPin && !v.Pending) || !calendarEdition(v.Edition) || !validDestination(v.Destination) || v.Evaluated.IsZero() || v.Pinned.After(v.Evaluated) {
		return false
	}
	if v.Counts == nil {
		return v.Pinned.IsZero()
	}
	return !v.Pinned.IsZero() && v.Counts.Valid(v.Pinned)
}

func PublishTelegramView(dir string, v TelegramView) error {
	if !v.Valid() || !filepath.IsAbs(dir) {
		return errors.New("invalid Telegram summary")
	}
	i, err := os.Lstat(dir)
	if err != nil || !i.IsDir() || i.Mode().Perm()&0027 != 0 {
		return errors.New("summary directory must be pre-created and protected against writes by readers")
	}
	f, err := os.CreateTemp(dir, ".briefing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = json.NewEncoder(f).Encode(v); err != nil {
		return err
	}
	if err = f.Chmod(0640); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, v.Edition+".json"))
}

func readTelegramView(dir, edition, destination string, now time.Time) (TelegramView, error) {
	var v TelegramView
	f, err := os.OpenFile(filepath.Join(dir, edition+".json"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return v, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0027 != 0 || info.Size() > 4096 {
		return v, errors.New("summary unavailable")
	}
	decoder := json.NewDecoder(io.LimitReader(f, 4097))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&v) != nil || decoder.Decode(new(any)) != io.EOF || !v.Valid() || v.Destination != destination || v.Edition != edition || v.Evaluated.After(now.Add(30*time.Second)) {
		return TelegramView{}, errors.New("summary unavailable")
	}
	return v, nil
}
