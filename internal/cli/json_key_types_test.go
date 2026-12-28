package cli

import (
	"go/ast"
	"go/build"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// jsonKeyInputTypes are the structs that READ JSON somebody else wrote. A key
// in one of them answers to that writer's vocabulary, not to furrow's output,
// so the one-key-one-type rule does not bind it. Every entry says whose input
// it is; a struct that furrow prints never belongs here.
var jsonKeyInputTypes = map[string]string{}

// jsonKeyUse is one place that writes a JSON key: a struct field's tag, or a
// string key of a map[string]any.
type jsonKeyUse struct {
	key   string
	class string // the JSON base type the value encodes to; "any" is undeclared
	where string
}

// TestJSONKeysHaveOneBaseType holds that a key has one type in every command's
// output: it type-checks every package in internal/ and fails when two writers
// of the same JSON key encode different JSON base types (a string here, an
// object there). It reads the source rather than a list of view types, so a
// struct nobody registered is still held, and so is a key that exists only in
// a map literal (the mutation envelope's extras, an error's `details`).
//
// What it cannot see: a value typed `any` (a config value is whatever the key
// holds), a key computed at run time, and a meaning that changes while the
// type stays put. Those are review's job.
//
// The same pass holds that no writer encodes a core.Task or a core.Epic but
// through taskRow and epicRow: the bare struct leaves out each key that holds
// nothing, so its rows differ in their keys. It is one test because a second
// pass of the type checker is ten seconds under -race.
func TestJSONKeysHaveOneBaseType(t *testing.T) {
	uses, bare := scanJSONKeys(t)
	for _, where := range bare {
		t.Errorf("%s writes a stored record as JSON itself — make it a row first (newTaskRow, newEpicRow), or its keys come and go with their values", where)
	}
	byKey := map[string]map[string][]string{}
	for _, u := range uses {
		if u.class == "any" {
			continue
		}
		if byKey[u.key] == nil {
			byKey[u.key] = map[string][]string{}
		}
		byKey[u.key][u.class] = append(byKey[u.key][u.class], u.where)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	collisions := 0
	for _, k := range keys {
		if len(byKey[k]) < 2 {
			continue
		}
		collisions++
		classes := make([]string, 0, len(byKey[k]))
		for c := range byKey[k] {
			classes = append(classes, c)
		}
		sort.Strings(classes)
		var b strings.Builder
		for _, c := range classes {
			sort.Strings(byKey[k][c])
			b.WriteString("\n    " + c + ": " + strings.Join(byKey[k][c], ", "))
		}
		t.Errorf("json key %q has %d base types:%s", k, len(classes), b.String())
	}
	if collisions > 0 {
		t.Logf("%d of %d keys collide: give the newer use its own key, or — only for a struct that READS foreign JSON — list it in jsonKeyInputTypes", collisions, len(keys))
	}
	if len(keys) < 150 {
		t.Fatalf("the scan found only %d keys: it is not reading the source it guards", len(keys))
	}
}

// jsonEmitters are package cli's functions that write a value given as `any`,
// or put one in an envelope: where a stored record could go out by itself.
var jsonEmitters = map[string]bool{"mustJSON": true, "printJSON": true, "printNDJSONValue": true, "emitObject": true, "emitList": true, "envelope": true}

// scanJSONKeys type-checks every non-test package under internal/ and returns
// each json-tagged struct field and each constant string key of a
// map[string]any, with the JSON base type its value encodes to, and each place
// that writes a stored record as JSON without making it a row.
func scanJSONKeys(t *testing.T) (uses []jsonKeyUse, bare []string) {
	t.Helper()
	const module = "github.com/akira-toriyama/furrow/v12/"
	root := filepath.Join("..", "..")
	dirs := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			dirs[filepath.Dir(path)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)
	seenInput := map[string]bool{}
	for dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		var files []*ast.File
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			if ok, err := build.Default.MatchFile(dir, e.Name()); err != nil || !ok {
				continue // another platform's file
			}
			f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			files = append(files, f)
		}
		rel, _ := filepath.Rel(root, dir)
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
		pkg, err := (&types.Config{Importer: imp}).Check(module+filepath.ToSlash(rel), fset, files, info)
		if err != nil {
			t.Fatalf("type-check %s: %v", rel, err)
		}
		at := func(n ast.Node) string {
			p := fset.Position(n.Pos())
			return filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line)
		}
		isAnyMap := func(e ast.Expr) bool {
			m, ok := info.TypeOf(e).Underlying().(*types.Map)
			if !ok {
				return false
			}
			k, ok := m.Key().Underlying().(*types.Basic)
			_, anyElem := m.Elem().Underlying().(*types.Interface)
			return ok && k.Kind() == types.String && anyElem
		}
		constKey := func(e ast.Expr) (string, bool) {
			tv, ok := info.Types[e]
			if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
				return "", false
			}
			return constant.StringVal(tv.Value), true
		}
		for _, f := range files {
			// A struct's json tags, wherever the struct is declared.
			var owner string
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.TypeSpec:
					owner = pkg.Name() + "." + x.Name.Name
					if _, input := jsonKeyInputTypes[owner]; input {
						seenInput[owner] = true
						return false
					}
				case *ast.StructType:
					for _, fld := range x.Fields.List {
						embedded := len(fld.Names) == 0 && pkg.Name() == "cli" && owner != "cli.taskRow" && owner != "cli.epicRow"
						if (fld.Tag != nil || embedded) && holdsStoredRecord(info.TypeOf(fld.Type)) {
							bare = append(bare, owner+" at "+at(fld))
						}
						if fld.Tag == nil {
							continue
						}
						tag := reflect.StructTag(strings.Trim(fld.Tag.Value, "`")).Get("json")
						key, _, _ := strings.Cut(tag, ",")
						if key == "" || key == "-" {
							continue
						}
						name := "(embedded)"
						if len(fld.Names) > 0 {
							name = fld.Names[0].Name
						}
						uses = append(uses, jsonKeyUse{key, jsonBaseType(info.TypeOf(fld.Type)), owner + "." + name})
					}
				case *ast.CallExpr:
					if fn, ok := x.Fun.(*ast.Ident); ok && pkg.Name() == "cli" && jsonEmitters[fn.Name] {
						for _, arg := range x.Args {
							if holdsStoredRecord(info.TypeOf(arg)) {
								bare = append(bare, fn.Name+" at "+at(x))
							}
						}
					}
				case *ast.CompositeLit:
					if !isAnyMap(x) {
						return true
					}
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if key, ok := constKey(kv.Key); ok {
							uses = append(uses, jsonKeyUse{key, jsonBaseType(info.TypeOf(kv.Value)), pkg.Name() + " map at " + at(kv)})
							if holdsStoredRecord(info.TypeOf(kv.Value)) {
								bare = append(bare, "the map at "+at(kv))
							}
						}
					}
				case *ast.AssignStmt:
					for i, lhs := range x.Lhs {
						ix, ok := lhs.(*ast.IndexExpr)
						if !ok || i >= len(x.Rhs) || !isAnyMap(ix.X) {
							continue
						}
						if key, ok := constKey(ix.Index); ok {
							uses = append(uses, jsonKeyUse{key, jsonBaseType(info.TypeOf(x.Rhs[i])), pkg.Name() + " map at " + at(ix)})
							if holdsStoredRecord(info.TypeOf(x.Rhs[i])) {
								bare = append(bare, "the map at "+at(ix))
							}
						}
					}
				}
				return true
			})
		}
	}
	for owner := range jsonKeyInputTypes {
		if !seenInput[owner] {
			t.Errorf("jsonKeyInputTypes lists %s, which no longer exists — drop the entry", owner)
		}
	}
	return uses, bare
}

// holdsStoredRecord reports whether typ is core.Task or core.Epic, or a
// pointer, list or map of them.
func holdsStoredRecord(typ types.Type) bool {
	switch u := typ.(type) {
	case *types.Pointer:
		return holdsStoredRecord(u.Elem())
	case *types.Slice:
		return holdsStoredRecord(u.Elem())
	case *types.Array:
		return holdsStoredRecord(u.Elem())
	case *types.Map:
		return holdsStoredRecord(u.Elem())
	case *types.Named:
		o := u.Obj()
		return o.Pkg() != nil && o.Pkg().Name() == "core" && (o.Name() == "Task" || o.Name() == "Epic")
	}
	return false
}

// jsonBaseType names what encoding/json writes for a Go type: string, number,
// bool, array or object. A pointer is its element (null is not a type), a
// time.Time is the string it encodes to, and an interface is "any" — the scan
// cannot know what it will hold. Nor can it for a type with its own
// MarshalJSON; one with MarshalText writes a string.
func jsonBaseType(typ types.Type) string {
	if typ == nil {
		return "any"
	}
	if isTime(typ) {
		return "string"
	}
	if _, ptr := typ.Underlying().(*types.Pointer); !ptr {
		ms := types.NewMethodSet(types.NewPointer(typ))
		for _, m := range []struct{ name, class string }{{"MarshalJSON", "any"}, {"MarshalText", "string"}} {
			if ms.Lookup(nil, m.name) != nil {
				return m.class
			}
		}
	}
	switch u := typ.Underlying().(type) {
	case *types.Pointer:
		return jsonBaseType(u.Elem())
	case *types.Basic:
		switch {
		case u.Info()&types.IsString != 0:
			return "string"
		case u.Info()&types.IsBoolean != 0:
			return "bool"
		case u.Info()&types.IsNumeric != 0:
			return "number"
		}
		return "any" // untyped nil
	case *types.Slice:
		if b, ok := u.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			return "string"
		}
		return "array"
	case *types.Array:
		return "array"
	case *types.Map, *types.Struct:
		return "object"
	}
	return "any"
}

func isTime(typ types.Type) bool {
	n, ok := typ.(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "time" && n.Obj().Name() == "Time"
}
