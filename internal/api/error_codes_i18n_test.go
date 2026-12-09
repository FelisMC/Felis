package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// untranslatedCodes are shown through a formatter or the HTTP status fallback, or never reach the panel.
var untranslatedCodes = map[string]bool{
	"internal": true, "panic": true, "unauthorized": true, "method_not_allowed": true, "wrong_caller": true,
	"not_ready": true, "start_failed": true, "world_reclaiming": true, "player_not_joined": true,
}

func TestPanelTranslatesEveryErrorCode(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]string{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "newError" {
				return true
			}
			if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				code, _ := strconv.Unquote(lit.Value)
				codes[code] = fset.Position(lit.Pos()).String()
			}
			return true
		})
	}
	if len(codes) < 100 {
		t.Fatalf("found only %d error codes, so the scan missed the handlers", len(codes))
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "panel", "src", "i18n", "resources", locale, "errors.json"))
		if err != nil {
			t.Fatal(err)
		}
		var table map[string]any
		if err := json.Unmarshal(raw, &table); err != nil {
			t.Fatal(err)
		}
		for code, at := range codes {
			if _, ok := table[code]; !ok && !untranslatedCodes[code] {
				t.Errorf("%s: %q has no %s message, so the panel shows the server's English text", at, code, locale)
			}
		}
	}
}
