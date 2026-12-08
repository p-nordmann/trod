package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

type sourceFile struct {
	Path  string `json:"path"`
	Topic string `json:"topic"`
	Text  string `json:"text"`
}

type compiledFile struct {
	source  sourceFile
	recipes []recipeInfo
	parsed  *syntax.File
	program *starlark.Program
}

// A library is every recipe and helper found in the recipe folders, compiled
// together so recipes and helpers can call each other across files.
type library struct {
	sources  []sourceFile
	files    []*compiledFile
	recipes  []recipeInfo
	problems []string
	revision string
}

var starlarkOptions = &syntax.FileOptions{Set: true, While: true, Recursion: true}

func readSources(roots []string) []sourceFile {
	var sources []sourceFile
	for _, root := range roots {
		if target, err := filepath.EvalSymlinks(root); err == nil {
			root = target
		}
		filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() && path != root && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			ext := filepath.Ext(path)
			if entry.IsDir() || (ext != ".recipe" && ext != ".star") {
				return nil
			}
			text, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			sources = append(sources, sourceFile{Path: path, Topic: strings.TrimSuffix(rel, ext), Text: string(text)})
			return nil
		})
	}
	return sources
}

func revisionOf(sources []sourceFile) string {
	sorted := append([]sourceFile(nil), sources...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	for _, s := range sorted {
		fmt.Fprintf(h, "%s\x00%d\x00%s", s.Path, len(s.Text), s.Text)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func buildLibrary(sources []sourceFile) *library {
	lib := &library{sources: sources, revision: revisionOf(sources)}
	owner := map[string]string{}
	for name := range builtinNames {
		owner[name] = "a builtin"
	}
	var parsed []*compiledFile
	for _, source := range sources {
		file := &compiledFile{source: source}
		code := source.Text
		if strings.HasSuffix(source.Path, ".recipe") {
			var err error
			code, file.recipes, err = compileRecipes(source.Path, source.Topic, source.Text)
			if err != nil {
				lib.problems = append(lib.problems, err.Error())
				continue
			}
		}
		f, err := starlarkOptions.Parse(source.Path, code, 0)
		if err != nil {
			lib.problems = append(lib.problems, err.Error())
			continue
		}
		clash := ""
		for _, name := range topLevelNames(f) {
			if other, taken := owner[name]; taken {
				clash = fmt.Sprintf("%s: %s is already defined by %s", source.Path, name, other)
				break
			}
		}
		if clash != "" {
			lib.problems = append(lib.problems, clash)
			continue
		}
		for _, name := range topLevelNames(f) {
			owner[name] = source.Path
		}
		file.parsed = f
		parsed = append(parsed, file)
	}
	isPredeclared := func(name string) bool { _, ok := owner[name]; return ok }
	for _, file := range parsed {
		program, err := starlark.FileProgram(file.parsed, isPredeclared)
		if err != nil {
			lib.problems = append(lib.problems, err.Error())
			continue
		}
		file.program = program
		lib.files = append(lib.files, file)
		lib.recipes = append(lib.recipes, file.recipes...)
	}
	sort.SliceStable(lib.recipes, func(i, j int) bool { return lib.recipes[i].Topic < lib.recipes[j].Topic })
	return lib
}

func topLevelNames(f *syntax.File) []string {
	var names []string
	for _, stmt := range f.Stmts {
		switch s := stmt.(type) {
		case *syntax.DefStmt:
			names = append(names, s.Name.Name)
		case *syntax.AssignStmt:
			syntax.Walk(s.LHS, func(n syntax.Node) bool {
				if id, ok := n.(*syntax.Ident); ok {
					names = append(names, id.Name)
				}
				return true
			})
		}
	}
	return names
}

func (lib *library) find(name string) (recipeInfo, bool) {
	for _, r := range lib.recipes {
		if r.Name == name {
			return r, true
		}
	}
	return recipeInfo{}, false
}

// instantiate runs every file's top level in one shared namespace. Files see
// each other's names through the shared dictionary, which Starlark consults
// at call time.
func (lib *library) instantiate(thread *starlark.Thread, builtins starlark.StringDict) (starlark.StringDict, error) {
	shared := starlark.StringDict{}
	for name, value := range builtins {
		shared[name] = value
	}
	for _, file := range lib.files {
		globals, err := file.program.Init(thread, shared)
		if err != nil {
			return nil, err
		}
		for name, value := range globals {
			value.Freeze()
			shared[name] = value
		}
	}
	return shared, nil
}
