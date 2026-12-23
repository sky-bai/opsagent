package examples_test

import (
	"io/fs"
	"slices"
	"testing"

	"github.com/sky-bai/opsagent/examples"
)

// A broad embed pattern could include private local files. Keep the expected
// file names independent of the on-disk contents.
func TestEmbeddedAllowlist(t *testing.T) {
	for _, tc := range []struct {
		files fs.FS
		want  []string
	}{
		{examples.Snapshots(), []string{"errors.json", "linux-disk.json", "linux-net.json", "missing.json", "mq.json", "mysql-lock.json", "mysql-pool.json", "network.json", "quiet.json", "redis.json", "slow.json"}},
		{examples.Reviews(), []string{"reviews/pool.json", "reviews/slow-query.json", "reviews/upstream.json"}},
	} {
		var got []string
		err := fs.WalkDir(tc.files, ".", func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				got = append(got, path)
			}
			return err
		})
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("embedded files %v, error %v", got, err)
		}
	}
	if examples.Runbook() == "" || examples.LockGuide() == "" {
		t.Fatal("missing runbook")
	}
}
