package app

import (
	"cmp"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

var errFleetMetadata = errors.New("请检查依赖元数据文件，要求 schema 1、汇总中的唯一服务、环境变量键名和可选的依赖别名，文件上限 256 KiB")
var fleetEnvName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

// Exact matches only. For example, MYSQL_PASSWORD, NO_REDIS_HOST and
// a generic DB_HOST are not evidence of a particular dependency.
func fleetKeyKind(key string) string {
	prefix, suffix, _ := strings.Cut(key, "_")
	if prefix != strings.ToUpper(prefix) {
		return ""
	}
	switch suffix {
	case "HOST", "ADDR", "URL", "DSN", "ENDPOINT", "BROKERS", "BOOTSTRAP_SERVERS":
		return fleetSystem(strings.ToLower(prefix))
	}
	return ""
}

func fleetSystem(system string) string {
	switch system {
	case "mysql", "redis":
		return system
	case "mq", "rabbitmq", "amqp", "kafka", "rocketmq", "pulsar":
		return "mq"
	}
	return ""
}

// Only accept a local projection of key names and aliased trace peers.
// Neither the current process environment nor raw spans are inspected.
func discoverFleet(path string, r fleetReport) ([]fleetEdge, error) {
	return readExport(path, func(src io.Reader) ([]fleetEdge, error) {
		var doc struct {
			Schema   int `json:"schema"`
			Services []struct {
				Service string   `json:"service"`
				Keys    []string `json:"keys"`
				Peers   []struct {
					System string `json:"system"`
					Alias  string `json:"alias"`
				} `json:"peers"`
			} `json:"services"`
		}
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodeLocalDocument(raw, &doc, 5, false) != nil ||
			doc.Schema != 1 || len(doc.Services) == 0 || len(doc.Services) > 256 {
			return nil, errFleetMetadata
		}
		allowed := make(map[string]bool, len(r.Services))
		for _, s := range r.Services {
			allowed[s.Service] = true
		}
		found := make(map[fleetEdge]bool)
		peers := 0
		for _, s := range doc.Services {
			peers += len(s.Peers)
			if !allowed[s.Service] || s.Keys == nil || len(s.Keys) > 256 || peers > fleetMaxEdges {
				return nil, errFleetMetadata
			}
			delete(allowed, s.Service)
			// A key alone has no identity. Avoid inventing an extra target
			// when a peer already identifies this family for this service.
			kinds := map[string]bool{}
			for _, p := range s.Peers {
				kind := fleetSystem(p.System)
				if kind == "" || !servicePattern.MatchString(p.Alias) {
					return nil, errFleetMetadata
				}
				if _, err := netip.ParseAddr(p.Alias); err == nil {
					return nil, errFleetMetadata
				}
				found[fleetEdge{s.Service, kind, p.Alias}] = true
				kinds[kind] = true
			}
			for _, key := range s.Keys {
				if !fleetEnvName.MatchString(key) {
					return nil, errFleetMetadata
				}
				if kind := fleetKeyKind(key); kind != "" && !kinds[kind] {
					found[fleetEdge{s.Service, kind, "unknown"}] = true
				}
			}
			if len(found) > fleetMaxEdges {
				return nil, errFleetMetadata
			}
		}
		edges := make([]fleetEdge, 0, len(found))
		for e := range found {
			edges = append(edges, e)
		}
		slices.SortFunc(edges, func(a, b fleetEdge) int {
			return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Target, b.Target))
		})
		return edges, nil
	})
}
