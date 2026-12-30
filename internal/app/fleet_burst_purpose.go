package app

import (
	"go/token"
	"regexp"
)

// Purpose labels come from a local, reviewed catalog. Never use log text or
// source comments as report markup, or apply a label from a different build.
type burstPurposeKey struct {
	Service  string `json:"service"`
	File     string `json:"file"`
	Revision string `json:"revision"`
	Function string `json:"function"`
}

type burstPurpose struct {
	burstPurposeKey
	Label string `json:"purpose_zh"`
}

type burstPurposes map[burstPurposeKey]string

var purposeLabel = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9 ，。、：；（）-]{1,96}$`)
var purposeChinese = regexp.MustCompile(`\p{Han}`)

func (c burstConfig) purposeMap(names []string) (burstPurposes, bool) {
	if len(c.Purposes) == 0 {
		return nil, true
	}
	if !c.CodeLocations || len(c.Purposes) > 256 {
		return nil, false
	}
	allowed := burstDependencyScope(names)
	labels := make(burstPurposes, len(c.Purposes))
	for _, p := range c.Purposes {
		key := p.burstPurposeKey
		if !allowed[p.Service] || !fleetRevision.MatchString(p.Revision) || len(p.File) > 256 || !fleetGoPath.MatchString(p.File) ||
			!token.IsIdentifier(p.Function) || len(p.Function) > 128 || labels[key] != "" ||
			!purposeLabel.MatchString(p.Label) || !purposeChinese.MatchString(p.Label) {
			return nil, false
		}
		labels[key] = p.Label
	}
	return labels, true
}

func (labels burstPurposes) lookup(l fleetLocation) string {
	if l.Status != "revision_matched" && l.Status != "tag_candidate" {
		return ""
	}
	return labels[burstPurposeKey{l.Service, l.File, l.Revision, l.Function}]
}
