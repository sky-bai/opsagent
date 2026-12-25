// A synthetic payment request. No database or network access.
package main

import (
	"encoding/json"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
)

type frame struct {
	Function string
	File     string
	Line     int
}

func main() {
	PayHandler()
}

// Capture the stack at the operation, while the caller is still on it.
func orderUpdate() {
	build, ok := debug.ReadBuildInfo()
	if !ok {
		panic("no build information")
	}
	settings := map[string]string{}
	for _, s := range build.Settings {
		settings[s.Key] = s.Value
	}
	var pcs [16]uintptr
	n := runtime.Callers(2, pcs[:]) // skip runtime.Callers and orderUpdate
	stack := runtime.CallersFrames(pcs[:n])
	var callers []frame
	for {
		f, more := stack.Next()
		if f.Function == "main.main" {
			break
		}
		callers = append(callers, frame{strings.TrimPrefix(f.Function, "main."), f.File, f.Line})
		if !more {
			break
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"Trace": "R8", "Span": "S7", "Attempt": 2, "Route": "POST /orders/{id}/pay",
		"Operation": "order_update", "Instance": "orders-a", "Version": "v1",
		"VCS": settings["vcs"], "Revision": settings["vcs.revision"],
		"Modified": settings["vcs.modified"], "Callers": callers,
	}); err != nil {
		panic(err)
	}
}
