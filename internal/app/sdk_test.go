package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/sky-bai/opsagent/examples"
	"github.com/sky-bai/opsagent/internal/app"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

// Compare the public report fields only. Transport and planner metadata stay private.
func TestSDKMatchesCLI(t *testing.T) {
	fixtures := examples.Snapshots()
	files, err := fs.Glob(fixtures, "*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v, %v", files, err)
	}
	ctx := context.Background()
	c := sdk.New()
	for _, file := range files {
		t.Run(file, func(t *testing.T) {
			raw, err := fixtures.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := app.Run(ctx, []string{"-case", strings.TrimSuffix(file, ".json"), "-json"}, &out); err != nil {
				t.Fatal(err)
			}
			var want sdk.Report
			if err := json.Unmarshal(out.Bytes(), &want); err != nil {
				t.Fatal(err)
			}
			var s sdk.Snapshot
			if err := json.Unmarshal(raw, &s); err != nil {
				t.Fatal(err)
			}
			for _, call := range []func() (sdk.Report, error){
				func() (sdk.Report, error) { return c.Diagnose(ctx, s) },
				func() (sdk.Report, error) { return c.DiagnoseJSON(ctx, raw) },
			} {
				got, err := call()
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("got %+v, %v, want %+v", got, err, want)
				}
			}
		})
	}
}
