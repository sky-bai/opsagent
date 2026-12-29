package app

import "time"

// Each event refers to the start of a window. Recovery concerns observed
// error lines. The series carries no identity for an underlying business bug.
type fleetIncident struct {
	Service      string          `json:"service"`
	Source       string          `json:"source"`
	State        string          `json:"state"`
	First        time.Time       `json:"first"`
	LastError    time.Time       `json:"last_error"`
	ErrorWindows int             `json:"error_windows"`
	Recoveries   int             `json:"recoveries"`
	Recurrences  int             `json:"recurrences"`
	Timeline     []incidentEvent `json:"timeline"`
}

type incidentEvent struct {
	At    time.Time `json:"at"`
	State string    `json:"state"`
}

func (s *fleetIncident) transition(at time.Time, state string) {
	if s.State != state {
		s.Timeline = append(s.Timeline, incidentEvent{At: at.UTC(), State: state})
		s.State = state
	}
}

func incidentComplete(w *fleetWindow) bool {
	return w != nil && w.Lines >= 20 && w.Lines == w.Labeled
}

// Preserve the original error volume as an anchor. A persistent drop in
// log volume must not become its own baseline for declaring recovery.
func incidentComparable(a, b verifyPoint) bool {
	if !incidentComplete(a.Window) || !incidentComplete(b.Window) || a.Minutes != b.Minutes {
		return false
	}
	prior, current := int64(a.Window.Lines), int64(b.Window.Lines)
	return current*5 >= prior*4 && current*5 <= prior*6
}

// Input is sorted by service, source, then time. The reader checks overlaps,
// rejects conflicts and collapses repeated exports before this state machine.
func buildFleetIncidents(points []verifyPoint) []fleetIncident {
	out := []fleetIncident{}
	var current *fleetIncident
	var previous, lastError verifyPoint
	var open bool
	for _, p := range points {
		if previous.Service != p.Service || previous.Source != p.Source {
			current = nil
		}
		end := previous.Start.Add(time.Duration(previous.Minutes) * time.Minute)
		adjacent := end.Equal(p.Start)
		if current != nil && !adjacent {
			current.transition(end, "interrupted")
		}
		if p.Window != nil && p.Window.Errors > 0 {
			if current == nil {
				out = append(out, fleetIncident{Service: p.Service, Source: p.Source, First: p.Start.UTC()})
				current = &out[len(out)-1]
				current.transition(p.Start, "opened")
			} else {
				switch current.State {
				case "recovered":
					current.Recurrences++
					current.transition(p.Start, "recurred")
				case "interrupted":
					current.transition(p.Start, "resumed")
				default:
					current.transition(p.Start, "sustained")
				}
			}
			open = true
			lastError = p
			current.ErrorWindows++
			current.LastError = p.Start.UTC()
		} else if current != nil {
			switch {
			case !incidentComplete(p.Window):
				current.transition(p.Start, "interrupted")
			case current.State == "recovered":
				// A complete, quiet window supplies no new episode.
			case !adjacent || !incidentComparable(previous, p) || (incidentComplete(lastError.Window) && !incidentComparable(lastError, p)):
				current.transition(p.Start, "interrupted")
			default:
				if open {
					current.Recoveries++
					open = false
				}
				current.transition(p.Start, "recovered")
			}
		}
		previous = p
	}
	return out
}
