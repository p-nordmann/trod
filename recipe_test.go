package main

import (
	"os"
	"strings"
	"testing"
)

func TestRecipeBlocksStayWhole(t *testing.T) {
	text := `@recipe demo "Demo"
cat <<'END' > notes.txt
first

@ask not_a_question "inside a here-document"
END
echo "a quoted

blank line" |
  tr a-z A-Z

# Explain the next step.

ls
@ask choice "Pick one" expect=word
`
	source, recipes, err := compileRecipes("demo.recipe", "demo", text)
	if err != nil {
		t.Fatal(err)
	}
	if len(recipes) != 1 || recipes[0].Title != "Demo" {
		t.Fatalf("recipes: %+v", recipes)
	}
	if got := strings.Count(source, "sh("); got != 2 {
		t.Fatalf("got %d shell blocks, want 2:\n%s", got, source)
	}
	for _, want := range []string{`note("Explain the next step.")`, `choice = input("Pick one", pick_from=_block14, expect="word")`} {
		if !strings.Contains(source, want) {
			t.Fatalf("missing %s in:\n%s", want, source)
		}
	}
	if strings.Count(source, "\n") != strings.Count(text, "\n") {
		t.Fatalf("compiled source does not keep the recipe's line numbers")
	}
	lib := buildLibrary([]sourceFile{{Path: "demo.recipe", Topic: "demo", Text: text}})
	if len(lib.problems) > 0 {
		t.Fatal(lib.problems)
	}
}

func TestRecipeErrorsPointAtTheLine(t *testing.T) {
	text := "@recipe demo \"Demo\"\n@if True\nls\n"
	_, _, err := compileRecipes("demo.recipe", "demo", text)
	if err == nil || !strings.Contains(err.Error(), "demo.recipe:2: @if is missing its @end") {
		t.Fatalf("got %v", err)
	}
}

func TestShellBlockOpen(t *testing.T) {
	cases := []struct {
		text string
		open bool
	}{
		{"ls -l", false},
		{"if [ -f x ]; then\n  echo yes\n", true},
		{"if [ -f x ]; then\n  echo yes\n\nfi", false},
		{"for f in *; do\n  echo \"$f\"\n", true},
		{"for f in *; do echo \"$f\"; done", false},
		{"case $x in\n  a) echo a ;;\n", true},
		{"case $x in\n  a) echo a ;;\nesac", false},
		{"{ echo a\n", true},
		{"{ echo a; } > out", false},
		{"begin\n  echo fish\n", true},
		{"begin\n  echo fish\nend", false},
		{"echo done if then end fi", false},
		{"grep -q end file && echo ok", false},
		{"echo ${HOME} {a,b}", false},
		{"echo 'if'\necho \"for\"", false},
		{"echo \"open", true},
		{"echo $'it\\'s", true},
		{"cat <<EOF\nif\nEOF", false},
		{"cat <<EOF\nbody", true},
		{"ls |", true},
		{"ls \\", true},
		{"echo hi # if comment", false},
		{"grep x <<< \"$v\"", false},
		{"echo $((1 << 4))", false},
		{"(( x = y<<2 ))", false},
		{"echo $(( (1+2) << 3 ))\ncat <<EOF\nbody", true},
	}
	for _, c := range cases {
		if got := shellBlockOpen(c.text); got != c.open {
			t.Errorf("shellBlockOpen(%q) = %v, want %v", c.text, got, c.open)
		}
	}
}

func TestRecipeNamesAndComments(t *testing.T) {
	for _, text := range []string{
		"@recipe demo \"Demo\"\nls\n@ask input \"Which input?\"\n",
		"@recipe demo \"Demo\"\nls\n@ask path \"Which path?\"\n",
		"@recipe demo \"Demo\"\n@let status = 1\n",
		"@recipe demo \"Demo\"\n@for note in [1]\nls\n@end\n",
		"@recipe demo \"Demo\"\nls\n@ask x \"Which?\" expect=//\n",
	} {
		if _, _, err := compileRecipes("demo.recipe", "demo", text); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	text := "@recipe a \"A\"\nls\n\n# Recipe b lists the root.\n\n@recipe b \"B\"\nls /\n"
	source, _, err := compileRecipes("demo.recipe", "demo", text)
	if err != nil || strings.Contains(source, "note(") {
		t.Fatalf("comment before @recipe b went into recipe a (%v):\n%s", err, source)
	}
}

func TestReadmeRecipeCompiles(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(string(readme), "```text\n")
	text, _, _ = strings.Cut(text, "```")
	lib := buildLibrary([]sourceFile{{Path: "readme.recipe", Topic: "readme", Text: text}})
	if len(lib.recipes) != 1 || len(lib.problems) > 0 {
		t.Fatalf("recipes: %+v, problems: %v", lib.recipes, lib.problems)
	}
}
