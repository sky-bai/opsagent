package app

import "context"

// Preserve all named targets. A key without a target is evidence for a
// family, not an extra instance to add alongside a known endpoint.
func combineFleetEdges(declared, discovered []fleetEdge) []fleetEdge {
	type family struct{ service, kind string }
	known := map[family]bool{}
	edges := append(declared, discovered...)
	for _, e := range edges {
		if e.Target != "unknown" {
			known[family{e.Service, e.Kind}] = true
		}
	}
	var out []fleetEdge
	for _, e := range edges {
		if e.Target != "unknown" || !known[family{e.Service, e.Kind}] {
			out = append(out, e)
		}
	}
	return out
}

// Each turn sees only verified negative observations, never raw model output.
// Re-use one immutable batch so different checks share a denominator.
func (r *fleetReport) followFleet(ctx context.Context, limit int, mode string, query fleetQuery) error {
	a := r.Investigation
	current := a.Hypothesis
	var missed []string
	for {
		switch current.Verdict {
		case "observed":
			a.Stop = "signal"
			return nil
		case "inconclusive":
			a.Stop = "incomplete"
			return nil
		case "skipped":
			a.Stop = "model_stop"
			return nil
		}
		missed = append(missed, current.Kind)
		if len(missed) == 3 {
			a.Stop = "exhausted"
			return nil
		}
		if len(missed) >= limit {
			a.Stop = "budget"
			return nil
		}
		if current.Fallback != "" {
			mode = "off"
		}
		h, err := chooseFleetHypothesis(ctx, *r, r.Topology, mode, query, missed...)
		if err != nil {
			return err
		}
		current = verifyFleetHypothesis(h, a.Rows, len(a.Requested))
		if current.Kind == "stop" {
			current.Limit = "模型选择结束，不再核查其他方向。"
		}
		a.Followups = append(a.Followups, current)
	}
}
