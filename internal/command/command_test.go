package command

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestExitAndStreams(t *testing.T) {
	for _, tc := range []struct {
		name               string
		args               []string
		code               int
		output, diagnostic string
	}{
		{"help", []string{"-h"}, 0, "-case", ""},
		{"subcommand help", []string{"collect", "-h"}, 0, "-snapshot", ""},
		{"diagnose", []string{"-case", "slow"}, 0, "orders-api", ""},
		{"unknown case", []string{"-case", "invalid"}, 1, "", "没有该场景"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := execute(context.Background(), tc.args, &out, &errOut)
			for _, pair := range [][2]string{{out.String(), tc.output}, {errOut.String(), tc.diagnostic}} {
				if code != tc.code || !strings.Contains(pair[0], pair[1]) || (pair[1] == "" && pair[0] != "") {
					t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
				}
			}
		})
	}
}
