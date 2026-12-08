package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

type recipeInfo struct {
	Name   string   `json:"name"`
	Title  string   `json:"title"`
	About  string   `json:"about,omitempty"`
	Topic  string   `json:"topic"`
	File   string   `json:"file"`
	Line   int      `json:"line"`
	Shells []string `json:"shells,omitempty"`
}

var (
	identPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	letPattern    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s*=([^=].*)$`)
	forPattern    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s+in\s+(.+)$`)
	shellVarUsage = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

	// Answers are bound as shell variables, so they must not take the name
	// of one a shell gives a meaning to.
	reservedShellNames = map[string]bool{
		"path": true, "fpath": true, "cdpath": true, "manpath": true, "status": true, "pipestatus": true,
		"argv": true, "history": true, "PATH": true, "HOME": true, "IFS": true, "PWD": true, "OLDPWD": true,
		"SHELL": true, "USER": true, "UID": true, "EUID": true, "PPID": true, "RANDOM": true, "SECONDS": true,
		"LINENO": true, "TERM": true, "PS1": true, "PS2": true, "hostname": true, "version": true, "fish_pid": true,
	}
)

// checkAnswerName refuses names that would hide a builtin from the rest of
// the recipe or a variable from the shell.
func (c *recipeCompiler) checkAnswerName(line int, name string) error {
	if builtinNames[name] {
		return c.errorf(line, "%s is a builtin; pick another name", name)
	}
	if reservedShellNames[name] || strings.HasPrefix(name, "_") {
		return c.errorf(line, "%s has a special meaning in some shells; pick another name", name)
	}
	return nil
}

type branch struct {
	keyword    string
	line       int
	statements int
	lastBlock  *shellBlock
}

type shellBlock struct {
	line     int
	text     string
	vars     []string
	captured bool
}

type recipeCompiler struct {
	file    string
	topic   string
	lines   []string
	out     []string
	recipes []recipeInfo
	stack   []*branch
	header  bool
	known   map[string]bool
	blocks  []*shellBlock
}

// compileRecipes turns a .recipe file into Starlark source in which every
// statement sits on the same line as the recipe text it came from, so that
// Starlark errors point at the author's lines.
func compileRecipes(file, topic, text string) (string, []recipeInfo, error) {
	if !utf8.ValidString(text) {
		return "", nil, fmt.Errorf("%s: not valid UTF-8", file)
	}
	lines := strings.Split(text, "\n")
	c := &recipeCompiler{file: file, topic: topic, lines: lines, out: make([]string, len(lines))}
	if err := c.compile(); err != nil {
		return "", nil, err
	}
	return strings.Join(c.out, "\n"), c.recipes, nil
}

func (c *recipeCompiler) errorf(line int, format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", c.file, line+1, fmt.Sprintf(format, args...))
}

func (c *recipeCompiler) compile() error {
	for i := 0; i < len(c.lines); {
		trimmed := strings.TrimSpace(c.lines[i])
		switch {
		case trimmed == "":
			i++
		case strings.HasPrefix(trimmed, "@"):
			if err := c.directive(i, trimmed); err != nil {
				return err
			}
			i++
		case len(c.stack) == 0:
			if !strings.HasPrefix(trimmed, "#") {
				return c.errorf(i, "expected @recipe before shell commands")
			}
			i++
		default:
			end, err := c.block(i)
			if err != nil {
				return err
			}
			i = end
		}
	}
	if err := c.closeRecipe(len(c.lines) - 1); err != nil {
		return err
	}
	for _, b := range c.blocks {
		c.out[b.line] = c.out[b.line] + compileBlockCall(b)
	}
	return nil
}

func compileBlockCall(b *shellBlock) string {
	return compileShellCall("sh", b.text, b.vars, b.captured)
}

func compileShellCall(function, command string, vars []string, captured bool) string {
	call := function + "(" + starlarkQuote(command)
	if len(vars) > 0 {
		var pairs []string
		for _, name := range vars {
			pairs = append(pairs, starlarkQuote(name)+": "+name)
		}
		call += ", vars={" + strings.Join(pairs, ", ") + "}"
	}
	if !captured {
		call += ", capture=False"
	}
	return call + ")"
}

func (c *recipeCompiler) block(start int) (int, error) {
	end := start + 1
	for {
		text := strings.Join(c.lines[start:end], "\n")
		open := shellBlockOpen(text)
		if end == len(c.lines) {
			if open {
				return 0, c.errorf(start, "shell block never ends: check its quotes, parentheses and here-documents")
			}
			break
		}
		next := strings.TrimSpace(c.lines[end])
		if !open && (next == "" || strings.HasPrefix(next, "@")) {
			break
		}
		end++
	}
	text := strings.Join(c.lines[start:end], "\n")
	if isCommentOnly(text) && c.introducesNextRecipe(end) {
		return end, nil
	}
	if isCommentOnly(text) {
		c.statement(start, "note("+starlarkQuote(commentText(text))+")")
		return end, nil
	}
	b := &shellBlock{line: start, text: text, vars: c.referencedAnswers(text)}
	c.blocks = append(c.blocks, b)
	c.statement(start, fmt.Sprintf("_block%d = ", start+1))
	c.top().lastBlock = b
	return end, nil
}

func (c *recipeCompiler) referencedAnswers(text string) []string {
	seen := map[string]bool{}
	for _, m := range shellVarUsage.FindAllStringSubmatch(text, -1) {
		if c.known[m[1]] {
			seen[m[1]] = true
		}
	}
	var names []string
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *recipeCompiler) top() *branch { return c.stack[len(c.stack)-1] }

func (c *recipeCompiler) indent() string { return strings.Repeat("    ", len(c.stack)) }

func (c *recipeCompiler) statement(line int, code string) {
	c.out[line] = c.indent() + code
	c.top().statements++
	c.header = false
}

func (c *recipeCompiler) directive(i int, trimmed string) error {
	name, rest, _ := strings.Cut(trimmed[1:], " ")
	rest = strings.TrimSpace(rest)
	if name == "recipe" {
		return c.startRecipe(i, rest)
	}
	if len(c.stack) == 0 {
		return c.errorf(i, "@%s must be inside a recipe", name)
	}
	switch name {
	case "about":
		if !c.header {
			return c.errorf(i, "@about must follow @recipe")
		}
		about := rest
		if unquoted, after, err := parseQuoted(rest); err == nil && after == "" {
			about = unquoted
		}
		c.recipes[len(c.recipes)-1].About = about
	case "shell":
		if !c.header {
			return c.errorf(i, "@shell must follow @recipe")
		}
		for _, shell := range strings.Fields(rest) {
			if shell != "bash" && shell != "zsh" && shell != "fish" {
				return c.errorf(i, "unknown shell %q: use bash, zsh or fish", shell)
			}
			c.recipes[len(c.recipes)-1].Shells = append(c.recipes[len(c.recipes)-1].Shells, shell)
		}
	case "ask":
		return c.ask(i, rest)
	case "jev":
		if rest != "on" && rest != "off" {
			return c.errorf(i, "use @jev on or @jev off")
		}
		c.statement(i, map[string]string{"on": "jev(True)", "off": "jev(False)"}[rest])
	case "call":
		if rest == "" {
			return c.errorf(i, "@call needs an expression")
		}
		c.statement(i, rest)
	case "let":
		m := letPattern.FindStringSubmatch(rest)
		if m == nil {
			return c.errorf(i, "expected @let name = expression")
		}
		for _, target := range strings.Split(m[1], ",") {
			if err := c.checkAnswerName(i, strings.TrimSpace(target)); err != nil {
				return err
			}
			c.known[strings.TrimSpace(target)] = true
		}
		c.statement(i, strings.TrimSpace(m[1])+" = "+strings.TrimSpace(m[2]))
	case "terminal":
		if rest == "" {
			return c.errorf(i, "@terminal needs a command")
		}
		c.statement(i, compileShellCall("terminal", rest, c.referencedAnswers(rest), true))
	case "return":
		c.statement(i, strings.TrimSpace("return "+rest))
	case "if":
		if rest == "" {
			return c.errorf(i, "@if needs a condition")
		}
		c.statement(i, "if "+rest+":")
		c.stack = append(c.stack, &branch{keyword: "if", line: i})
	case "for":
		m := forPattern.FindStringSubmatch(rest)
		if m == nil {
			return c.errorf(i, "expected @for name in expression")
		}
		for _, target := range strings.Split(m[1], ",") {
			if err := c.checkAnswerName(i, strings.TrimSpace(target)); err != nil {
				return err
			}
			c.known[strings.TrimSpace(target)] = true
		}
		c.statement(i, "for "+rest+":")
		c.stack = append(c.stack, &branch{keyword: "for", line: i})
	case "elif", "else":
		if err := c.closeBranch(i, name, "if", "elif"); err != nil {
			return err
		}
		if name == "elif" {
			if rest == "" {
				return c.errorf(i, "@elif needs a condition")
			}
			c.out[i] = c.indent() + "elif " + rest + ":"
		} else {
			c.out[i] = c.indent() + "else:"
		}
		c.stack = append(c.stack, &branch{keyword: name, line: i})
	case "end":
		return c.closeBranch(i, name, "if", "elif", "else", "for")
	default:
		return c.errorf(i, "unknown directive @%s", name)
	}
	return nil
}

func (c *recipeCompiler) closeBranch(i int, directive string, allowed ...string) error {
	b := c.top()
	ok := false
	for _, keyword := range allowed {
		ok = ok || b.keyword == keyword
	}
	if !ok {
		return c.errorf(i, "@%s without a matching @if or @for", directive)
	}
	if b.statements == 0 {
		return c.errorf(b.line, "@%s has no steps", b.keyword)
	}
	c.stack = c.stack[:len(c.stack)-1]
	return nil
}

func (c *recipeCompiler) startRecipe(i int, rest string) error {
	if err := c.closeRecipe(i); err != nil {
		return err
	}
	name, after, _ := strings.Cut(rest, " ")
	if !identPattern.MatchString(name) {
		return c.errorf(i, "expected @recipe name \"Title\"")
	}
	title, after, err := parseQuoted(strings.TrimSpace(after))
	if err != nil || after != "" || title == "" {
		return c.errorf(i, "expected @recipe name \"Title\"")
	}
	c.recipes = append(c.recipes, recipeInfo{Name: name, Title: title, Topic: c.topic, File: c.file, Line: i + 1})
	c.out[i] = "def " + name + "():"
	c.stack = []*branch{{keyword: "recipe", line: i}}
	c.header = true
	c.known = map[string]bool{}
	return nil
}

func (c *recipeCompiler) closeRecipe(i int) error {
	if len(c.stack) == 0 {
		return nil
	}
	if len(c.stack) > 1 {
		return c.errorf(c.top().line, "@%s is missing its @end", c.top().keyword)
	}
	if c.stack[0].statements == 0 {
		return c.errorf(c.stack[0].line, "recipe has no steps")
	}
	c.stack = nil
	return nil
}

func (c *recipeCompiler) ask(i int, rest string) error {
	name, after, _ := strings.Cut(rest, " ")
	if !identPattern.MatchString(name) {
		return c.errorf(i, "expected @ask name \"Question\"")
	}
	if err := c.checkAnswerName(i, name); err != nil {
		return err
	}
	question, after, err := parseQuoted(strings.TrimSpace(after))
	if err != nil || question == "" {
		return c.errorf(i, "expected @ask name \"Question\"")
	}
	call := "input(" + starlarkQuote(question)
	if source := c.lastBlock(); source != nil {
		source.captured = true
		call += fmt.Sprintf(", pick_from=_block%d", source.line+1)
	}
	if after != "" {
		expect, ok := strings.CutPrefix(after, "expect=")
		if !ok {
			return c.errorf(i, "unknown @ask option %q: only expect= is supported", after)
		}
		expect = strings.TrimSpace(expect)
		if _, err := expectPreset(expect); err != nil {
			return c.errorf(i, "%v", err)
		}
		call += ", expect=" + starlarkQuote(expect)
	}
	c.known[name] = true
	c.statement(i, name+" = "+call+")")
	return nil
}

func (c *recipeCompiler) lastBlock() *shellBlock {
	for i := len(c.stack) - 1; i >= 0; i-- {
		if c.stack[i].lastBlock != nil {
			return c.stack[i].lastBlock
		}
	}
	return nil
}

// introducesNextRecipe tells whether only blank lines separate line from the
// next @recipe or the end of the file: comments there belong to what follows.
func (c *recipeCompiler) introducesNextRecipe(line int) bool {
	for ; line < len(c.lines); line++ {
		trimmed := strings.TrimSpace(c.lines[line])
		if trimmed != "" {
			return strings.HasPrefix(trimmed, "@recipe ")
		}
	}
	return true
}

func isCommentOnly(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			return false
		}
	}
	return true
}

func commentText(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "#")
		lines = append(lines, strings.TrimPrefix(line, " "))
	}
	return strings.Join(lines, "\n")
}

func parseQuoted(s string) (value, rest string, err error) {
	if s == "" || (s[0] != '"' && s[0] != '\'') {
		return "", s, fmt.Errorf("expected a quoted string")
	}
	quote := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case s[i] == quote:
			return b.String(), strings.TrimSpace(s[i+1:]), nil
		default:
			b.WriteByte(s[i])
		}
	}
	return "", s, fmt.Errorf("unterminated string")
}

func starlarkQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '"':
			b.WriteString(`\"`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
