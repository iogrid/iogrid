package fault

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These say the words of an error that is one of their own service: they have compared it before.
var ownWords = map[string]int{
	"services/build-gateway/internal/server/routes.go Fail":                           19,
	"services/build-gateway/internal/server/installs.go installError":                 1,
	"services/build-gateway/internal/server/installs.go newLink":                      1,
	"services/identity-svc/internal/server/handlers/handlers.go writeAuthErrorAdvice": 1,
	"services/identity-svc/internal/server/handlers/sessions.go jsonRevokeSession":    1,
	"shared/server/size.go BodySize":                                                  2,
	// A stand-in for tests: the platform answers so, and our log shows it.
	"services/identity-svc/internal/notice/standin/standin.go putType": 1,
	"services/identity-svc/internal/notice/standin/standin.go post":    1,
}

// writes finds a call that answers with the words of an error: err.Error(), or the error
// itself in a call of fmt.
func writes(call *ast.CallExpr) bool {
	if len(call.Args) < 2 {
		return false
	}
	if w, ok := call.Args[0].(*ast.Ident); !ok || w.Name != "w" {
		return false
	}
	of, _ := call.Fun.(*ast.SelectorExpr)
	pkg := ""
	if of != nil {
		if x, ok := of.X.(*ast.Ident); ok {
			pkg = x.Name
		}
	}
	found := false
	for _, arg := range call.Args[1:] {
		ast.Inspect(arg, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if s, ok := n.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Error" && len(n.Args) == 0 {
					found = true
				}
			case *ast.Ident:
				found = found || pkg == "fmt" && regexp.MustCompile(`^(err|[a-z]+Err)$`).MatchString(n.Name)
			}
			return true
		})
	}
	return found
}

// Every answer of every service goes through this package, also one that somebody writes tomorrow.
func TestNobodyAnswersWithAnError(t *testing.T) {
	root := filepath.Join("..", "..")
	files := token.NewFileSet()
	own, connects := map[string]int{}, 0
	for _, dir := range []string{"services", "shared"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(files, path, nil, 0)
			if err != nil {
				return err
			}
			name, _ := filepath.Rel(root, path)
			for _, d := range file.Decls {
				within := filepath.ToSlash(name) + " "
				if f, ok := d.(*ast.FuncDecl); ok {
					within += f.Name.Name
				}
				ast.Inspect(d, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					var text bytes.Buffer
					_ = printer.Fprint(&text, files, call.Fun)
					switch {
					case writes(call):
						own[within]++
						if own[within] > ownWords[within] {
							t.Errorf("%s: %s answers with the words of an error; they go through package fault", files.Position(call.Pos()), within)
						}
					case regexp.MustCompile(`connect\.New[A-Za-z]+Handler$`).MatchString(text.String()):
						connects++
						var whole bytes.Buffer
						_ = printer.Fprint(&whole, files, file)
						text.Reset()
						_ = printer.Fprint(&text, files, call)
						here := strings.Contains(text.String(), "connect.WithInterceptors(fault.Interceptor()")
						named := strings.Contains(text.String(), "faults)") &&
							regexp.MustCompile(`faults\b.*:= .*connect\.WithInterceptors\(fault\.Interceptor\(\)`).Match(whole.Bytes())
						if !here && !named {
							t.Errorf("%s: a Connect service without fault.Interceptor() as the first of its interceptors", files.Position(call.Pos()))
						}
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for within, n := range ownWords {
		if own[within] != n {
			t.Errorf("%s: %d answers with words of its own, and %d stand here", within, own[within], n)
		}
	}
	if connects < 12 {
		t.Errorf("only %d Connect services found", connects)
	}
}
