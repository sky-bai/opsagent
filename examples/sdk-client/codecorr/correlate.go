package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
)

type request struct {
	Trace     string `json:"trace"`
	Span      string `json:"span"`
	Attempt   int    `json:"attempt"`
	Route     string `json:"route"`
	Operation string `json:"operation"`
	Instance  string `json:"instance"`
	Version   string `json:"version"`
}

// The request is the matched txcorr fixture plus a simulated instance and release.
var target = request{"R8", "S7", 2, "POST /orders/{id}/pay", "order_update", "orders-a", "v1"}

type frame struct {
	Function string `json:"function"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

type observation struct {
	request
	VCS, Revision, Modified string
	Callers                 []frame // innermost first
}

type sample struct {
	event          observation
	deployed, head string
	source         []byte // git show at the deployment record's revision
}

type report struct {
	Request  *request `json:"request,omitempty"`
	Status   string   `json:"status"`
	Deployed string   `json:"deployed_revision,omitempty"`
	Head     string   `json:"checkout_revision,omitempty"`
	Chain    []frame  `json:"call_chain,omitempty"`
	Next     string   `json:"next_check"`
}

func correlate(s sample) report {
	e := s.event
	stop := func(status, next string) report { return report{Status: status, Next: next} }
	switch {
	case e.request != target:
		return stop("scope_mismatch", "verify_request_and_instance")
	case s.deployed == "" || e.VCS != "git" || e.Revision == "" || e.Modified == "":
		return stop("unknown_build", "obtain_build_metadata")
	case e.Modified != "false":
		return stop("unverified_tree", "verify_build_inputs")
	case e.Revision != s.deployed:
		return stop("revision_mismatch", "verify_deployment")
	case len(s.source) == 0:
		return stop("missing_source", "retrieve_deployed_source")
	case !matches(s.source, e.Callers):
		return stop("unverified_stack", "inspect_operation_frames")
	}
	chain := slices.Clone(e.Callers)
	slices.Reverse(chain)
	return report{
		Request: &e.request, Status: "matched", Deployed: s.deployed, Head: s.head,
		Chain: chain, Next: "inspect_transaction_boundary",
	}
}

// This fixture has exactly three plain functions with direct calls. Check
// the callee as well as the enclosing function and line. Reject other shapes.
func matches(src []byte, callers []frame) bool {
	expected := []string{"UpdateOrder", "PayOrder", "PayHandler"}
	if len(callers) != len(expected) {
		return false
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "orders.go", src, 0)
	if err != nil || file.Name.Name != "main" {
		return false
	}
	callee := "orderUpdate"
	for i, f := range callers {
		if f.File != "example.com/orders/orders.go" || f.Function != expected[i] || !directCall(set, file, f, callee) {
			return false
		}
		callee = f.Function
	}
	return true
}

func directCall(set *token.FileSet, file *ast.File, f frame, callee string) bool {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || fn.Name.Name != f.Function {
			continue
		}
		for _, stmt := range fn.Body.List {
			expr, ok := stmt.(*ast.ExprStmt)
			if !ok {
				continue
			}
			call, ok := expr.X.(*ast.CallExpr)
			if !ok || set.PositionFor(call.Pos(), false).Line != f.Line {
				continue
			}
			id, ok := call.Fun.(*ast.Ident)
			if ok && id.Name == callee {
				return true
			}
		}
	}
	return false
}
