package behavior

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/BlancheNef/phone2/src/internal/record"
	"github.com/BlancheNef/phone2/src/trajectory"
)

// Only observed app boundaries and structural page paths enter the offline history.
type departure struct {
	From, Page, To, ToPage string
	At                     int64
}

type Journal struct {
	dir        string
	sessions   [][]departure
	newSession bool
	added      int
	refreshing chan struct{}
}

func Open(dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	j := &Journal{dir: dir, newSession: true, refreshing: make(chan struct{}, 1)}
	data, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err == nil {
		err = json.Unmarshal(data, &j.sessions)
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return j, nil
}

func (j *Journal) Record(p trajectory.Snapshot, at time.Time, split bool) error {
	if split {
		j.newSession = true
	}
	if p.Event.Type != "app_changed" || len(p.Trajectory) == 0 {
		return nil
	}
	last := p.Trajectory[len(p.Trajectory)-1]
	e := departure{From: last.Bundle, To: p.Current.Bundle, At: at.Unix()}
	if last.Page != nil {
		e.Page = last.Page.Path
	}
	if p.Current.Page != nil {
		e.ToPage = p.Current.Page.Path
	}
	if j.newSession || len(j.sessions) == 0 {
		j.sessions = append(j.sessions, nil)
		j.newSession = false
	}
	i := len(j.sessions) - 1
	j.sessions[i] = append(j.sessions[i], e)
	// Bound local storage and the offline HTTP body; trim oldest boundaries first.
	for {
		data, err := json.Marshal(j.sessions)
		if err != nil {
			return err
		}
		if len(data) <= 96*1024 {
			if err = record.SavePrivate(j.dir, "sessions.json", data); err == nil {
				j.added++
			}
			return err
		}
		j.sessions[0] = j.sessions[0][1:]
		if len(j.sessions[0]) == 0 {
			j.sessions = j.sessions[1:]
		}
	}
}
