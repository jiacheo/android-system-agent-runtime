//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Event is a visible record of something that happened to an Agent (stop reasons, crashes, revokes).
type Event struct {
	At     int64  `json:"at"`
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
}

// TaskRec is the persistent part of a hosted task.
type TaskRec struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Argv     []string          `json:"argv"`
	Cwd      string            `json:"cwd,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Recovery string            `json:"recovery"` // none | rearm
	Key      string            `json:"key,omitempty"`
	State    string            `json:"state"` // running | exited | cancelled | interrupted | stopped
	Exit     *int              `json:"exit,omitempty"`
	Signal   string            `json:"signal,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	Started  int64             `json:"started"`
	Ended    int64             `json:"ended,omitempty"`
	Runs     int               `json:"runs"`
}

// Agent is one registered Agent identity: (Android user, package, signing certificate, agent name).
// The identity is computed by the system from the caller's UID; an app never supplies it.
type Agent struct {
	ID            string     `json:"id"`
	User          int        `json:"user"`
	Pkg           string     `json:"pkg"`
	Cert          string     `json:"cert"`
	Name          string     `json:"name"`
	AppLabel      string     `json:"appLabel"`
	Consent       string     `json:"consent"` // pending | allowed | denied | revoked
	Orphaned      bool       `json:"orphaned,omitempty"`
	RestoreOffer  bool       `json:"restoreOffer,omitempty"`
	Retained      bool       `json:"retained,omitempty"` // an old environment kept after the user chose a fresh one
	Paused        bool       `json:"paused,omitempty"`
	PauseReason   string     `json:"pauseReason,omitempty"`
	StoppedByUser bool       `json:"stoppedByUser,omitempty"`
	Interrupted   *Event     `json:"interrupted,omitempty"`
	Limited       *Event     `json:"limited,omitempty"`
	Idx           int        `json:"idx,omitempty"`
	EnvCreated    bool       `json:"envCreated,omitempty"`
	Net           bool       `json:"net"`
	Tasks         []*TaskRec `json:"tasks,omitempty"`
	GuiWasRunning bool       `json:"guiWasRunning,omitempty"`
	Events        []Event    `json:"events,omitempty"`
	Created       int64      `json:"created"`
}

type Registry struct {
	BootID string            `json:"bootId"`
	Agents map[string]*Agent `json:"agents"`
}

func agentID(user int, pkg, cert, name string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s", user, pkg, cert, name)))
	return hex.EncodeToString(h[:10])
}

func now() int64 { return time.Now().UnixMilli() }

func (a *Agent) event(kind, reason string) Event {
	e := Event{At: now(), Kind: kind, Reason: reason}
	a.Events = append(a.Events, e)
	if len(a.Events) > 30 {
		a.Events = a.Events[len(a.Events)-30:]
	}
	logf("agent %s (%s/%s): %s %s", a.ID, a.Pkg, a.Name, kind, reason)
	return e
}

// Environment UIDs come from Android's OEM-reserved system AID block (5000-5999). netd's eBPF firewall passes
// system UIDs (app id below 10000) through its allow-list chains: Doze, standby and, from Android 15, the
// BACKGROUND chain. An app-range UID that ActivityManager never tracks can never be allow-listed there, so its
// packets are dropped at socket egress. A device whose vendor AIDs use this block moves it with
// persist.sar.uid_base (5000..9490: above Android's own system and network IDs, below the special IDs at 9997).
// Two UIDs per environment, index below 250. An environment whose UIDs something else on the device already runs
// as is refused (ensureUp).
const (
	defaultUIDBase = 5000
	legacyUIDBase  = 70000 // runtime 1.0 (Android 14 only); volumes created then are re-owned on mount
)

var uidBaseOnce sync.Once
var uidBaseVal int

func uidBase() int {
	uidBaseOnce.Do(func() {
		uidBaseVal = defaultUIDBase
		if b, err := strconv.Atoi(sysprop("persist.sar.uid_base", "")); err == nil && b >= 5000 && b+2*250 <= 9990 {
			uidBaseVal = b
		}
	})
	return uidBaseVal
}

func (a *Agent) agentUID() int { return a.User*100000 + uidBase() + a.Idx*2 }
func (a *Agent) guiUID() int   { return a.agentUID() + 1 }

func (a *Agent) task(id string) *TaskRec {
	for _, t := range a.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// keep the task list bounded: drop the oldest finished records
func (a *Agent) pruneTasks() {
	if len(a.Tasks) <= 50 {
		return
	}
	sort.SliceStable(a.Tasks, func(i, j int) bool { return a.Tasks[i].Started < a.Tasks[j].Started })
	out := a.Tasks[:0]
	drop := len(a.Tasks) - 50
	for _, t := range a.Tasks {
		if drop > 0 && t.State != "running" {
			drop--
			continue
		}
		out = append(out, t)
	}
	a.Tasks = out
}

func loadRegistry(path string) *Registry {
	r := &Registry{Agents: map[string]*Agent{}}
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, r); err != nil {
			logf("registry unreadable, keeping a copy: %v", err)
			os.WriteFile(path+".corrupt", b, 0600)
			r = &Registry{Agents: map[string]*Agent{}}
		}
	}
	if r.Agents == nil {
		r.Agents = map[string]*Agent{}
	}
	return r
}

func (r *Registry) save(path string) error {
	b, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	f, err := os.Open(tmp)
	if err == nil {
		f.Sync()
		f.Close()
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

func (r *Registry) usedIdx() map[int]bool {
	m := map[int]bool{}
	for _, a := range r.Agents {
		if a.Idx > 0 {
			m[a.Idx] = true
		}
	}
	return m
}
