package daemon

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
	"time"
)

// The desktop owns the inherited socket. A new connection invalidates all
// outstanding resume commands, including those queued before maintenance.
type localGate struct {
	generation uint64
	connected  bool
	allowed    bool
}

type localSnapshot struct {
	Healthy      bool              `json:"healthy"`
	Registration string            `json:"registration"`
	Generation   uint64            `json:"generation"`
	Connected    bool              `json:"connected"`
	Paused       bool              `json:"paused"`
	Claims       int               `json:"claims"`
	Active       int64             `json:"active"`
	Tasks        map[string]string `json:"tasks"`
}

func (d *Daemon) localConnection(connected bool) {
	if !d.cfg.LocalControl {
		return
	}
	d.claimMu.Lock()
	defer d.claimMu.Unlock()
	d.localHeartbeats = nil
	d.localGate = localGate{generation: d.localGate.generation + 1, connected: connected}
}
func (d *Daemon) localFreeze() {
	d.claimMu.Lock()
	defer d.claimMu.Unlock()
	d.localGate.generation++
	d.localGate.allowed = false
}
func (d *Daemon) localResume(g uint64) bool {
	d.claimMu.Lock()
	defer d.claimMu.Unlock()
	if !d.cfg.LocalControl || !d.localGate.connected || d.localGate.generation != g || !d.ShutdownCleanupConfirmed() || d.claimsInFlight != 0 {
		return false
	}
	d.localGate.allowed = true
	return true
}
func (d *Daemon) localHeartbeat(id string) {
	if !d.cfg.LocalControl {
		return
	}
	d.claimMu.Lock()
	defer d.claimMu.Unlock()
	if d.localHeartbeats == nil {
		d.localHeartbeats = map[string]time.Time{}
	}
	d.localHeartbeats[id] = time.Now()
}

func (d *Daemon) localStatus() localSnapshot {
	ids := d.allRuntimeIDs()
	var enabled []string
	for _, id := range ids {
		if rt := d.findRuntime(id); rt != nil && (rt.Provider == "claude" || rt.Provider == "codex") {
			enabled = append(enabled, id)
		}
	}
	sort.Strings(enabled)
	d.claimMu.Lock()
	gate := d.localGate
	s := localSnapshot{Generation: gate.generation, Connected: gate.connected, Paused: !gate.allowed, Claims: d.claimsInFlight, Active: d.activeTasks.Load(), Tasks: map[string]string{}}
	s.Registration = strings.Join(enabled, ",")
	s.Healthy = gate.connected && len(enabled) > 0
	for _, rid := range enabled {
		if time.Since(d.localHeartbeats[rid]) > d.wsHeartbeatFreshness() {
			s.Healthy = false
		}
	}
	d.claimMu.Unlock()
	active, _ := d.snapshotTaskSummaries()
	for _, task := range active {
		s.Tasks[task.TaskID] = task.Phase
	}
	return s
}

func (d *Daemon) ServeLocalControl(channel io.ReadWriter) {
	defer d.localConnection(false)
	in, out := json.NewDecoder(channel), json.NewEncoder(channel)
	for {
		var command struct {
			Action     string
			Generation uint64
		}
		if in.Decode(&command) != nil {
			return
		}
		switch command.Action {
		case "freeze":
			d.localFreeze()
		case "resume":
			d.localResume(command.Generation)
		case "status":
		default:
			return
		}
		if out.Encode(d.localStatus()) != nil {
			return
		}
	}
}
