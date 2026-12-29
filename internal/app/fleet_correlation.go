package app

import "slices"

// A group records co-occurrence in one aligned window, not event order,
// service dependencies or a shared cause. Window numbers start at one.
type fleetCorrelation struct {
	Window   int      `json:"window"`
	Services []string `json:"services"`
	Started  []string `json:"started"`
}

func correlateFleet(r fleetReport) []fleetCorrelation {
	groups := make([]fleetCorrelation, 0)
	if len(r.Services) < 2 {
		return groups
	}
	// Keep one membership list per window instead of expanding every pair.
	// readFleet guarantees distinct services and aligned windows.
	for i := range r.Services[0].Windows {
		group := fleetCorrelation{Window: i + 1, Started: []string{}}
		for _, s := range r.Services {
			w := s.Windows[i]
			if w == nil || w.Errors == 0 {
				continue
			}
			group.Services = append(group.Services, s.Service)
			// Partial labels still establish an observed error, but only
			// adjacent complete observations can establish a transition.
			if i == 0 || w.Labeled != w.Lines {
				continue
			}
			prev := s.Windows[i-1]
			if prev != nil && prev.Lines > 0 && prev.Labeled == prev.Lines && prev.Errors == 0 {
				group.Started = append(group.Started, s.Service)
			}
		}
		if len(group.Services) >= 2 {
			slices.Sort(group.Services)
			slices.Sort(group.Started)
			groups = append(groups, group)
		}
	}
	return groups
}
