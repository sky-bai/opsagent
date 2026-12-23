// Package examples embeds only the fictional fixtures shipped with OpsAgent.
package examples

import "embed"

// Keep this allowlist explicit: a local incident file must never enter a build.
//
//go:embed slow.json errors.json mq.json network.json quiet.json missing.json redis.json
//go:embed mysql-pool.json mysql-lock.json linux-disk.json linux-net.json
var snapshots embed.FS

//go:embed reviews/pool.json reviews/slow-query.json reviews/upstream.json
var reviews embed.FS

//go:embed runbook.md
var runbook string

//go:embed lock-guide.md
var lockGuide string

// Snapshots returns the built-in incident snapshots, relative to this directory.
func Snapshots() embed.FS { return snapshots }

// Reviews returns the three synthetic incident reviews under reviews/.
func Reviews() embed.FS { return reviews }

// Runbook returns the sample operations guide.
func Runbook() string { return runbook }

// LockGuide returns the sample database locking guide.
func LockGuide() string { return lockGuide }
