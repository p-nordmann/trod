package main

import (
	"fmt"
	"strings"
)

// stepScript is the code the adapter sources to carry out one request in the
// operator's own shell. Answers are bound as local variables for that step
// only, so earlier values of the same names come back afterwards.
func stepScript(shell string, req *request, channel string) string {
	out, errFile, value := channelFiles(channel, req.Seq)
	if shell == "fish" {
		return fishStep(req, out, errFile, value)
	}
	q := ansiQuote
	var b strings.Builder
	if visible(req) {
		fmt.Fprintf(&b, "builtin printf '%%s' %s\n", q(stepHeader(req)))
	}
	for _, v := range req.Vars {
		fmt.Fprintf(&b, "local %s=%s\n", v.Name, q(v.Value))
	}
	switch {
	case req.Kind == kindGet:
		fmt.Fprintf(&b, "if [[ -n ${%s+x} ]]; then builtin printf '%%s' \"${%s}\" > %s; fi\n", req.Name, req.Name, q(value))
	case req.Kind == kindQuery:
		fmt.Fprintf(&b, "( eval %s ) > %s 2> %s < /dev/null\n", q(req.Command), q(out), q(errFile))
	case req.Capture:
		fmt.Fprintf(&b, "{ eval %s\n} > >(command %s tee %s)\n", q(req.Command), q(trodBinary()), q(out))
	default:
		fmt.Fprintf(&b, "eval %s\n", q(req.Command))
	}
	return b.String()
}

// fishStep runs quiet queries in a child fish: fish has no subshell, and an
// exit or return in the query would otherwise end the adapter's loop.
func fishStep(req *request, out, errFile, value string) string {
	q := fishQuote
	var b strings.Builder
	if visible(req) {
		fmt.Fprintf(&b, "printf '%%s' %s\n", q(stepHeader(req)))
	}
	scope := "-l"
	if req.Kind == kindQuery {
		scope = "-lx"
	}
	for _, v := range req.Vars {
		fmt.Fprintf(&b, "set %s %s %s\n", scope, v.Name, q(v.Value))
	}
	switch {
	case req.Kind == kindGet:
		fmt.Fprintf(&b, "if set -q %s\n    printf '%%s' \"$%s\" > %s\nend\n", req.Name, req.Name, q(value))
		b.WriteString("set -g __tr_status 0\n")
	case req.Kind == kindQuery:
		b.WriteString("set -l __tr_fish (status fish-path)\n")
		fmt.Fprintf(&b, "$__tr_fish --no-config -c %s > %s 2> %s < /dev/null\n", q(req.Command), q(out), q(errFile))
		b.WriteString("set -g __tr_status $status\n")
	case req.Capture:
		fmt.Fprintf(&b, "begin\n    eval %s\nend | command %s tee %s\n", q(req.Command), q(trodBinary()), q(out))
		b.WriteString("set -g __tr_status $pipestatus[1]\n")
	default:
		fmt.Fprintf(&b, "eval %s\n", q(req.Command))
		b.WriteString("set -g __tr_status $status\n")
	}
	return b.String()
}

// ansiQuote quotes s as $'...', which bash and zsh read back unchanged.
func ansiQuote(s string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\'':
			b.WriteString(`\'`)
		case c == '\n':
			b.WriteString(`\n`)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("'")
	return b.String()
}

func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func visible(req *request) bool { return req.Kind != kindQuery && req.Kind != kindGet }

// stepHeader is what stays in the scrollback above a visible block's output.
func stepHeader(req *request) string {
	var b strings.Builder
	for i, text := range strings.Split(req.Command, "\n") {
		mark := "  "
		if i == 0 {
			mark = "› "
		}
		b.WriteString(styleCyan + styleBold + mark + styleReset + styleBold + printable(text) + styleReset)
		if i == 0 && len(req.Vars) > 0 {
			b.WriteString(styleDim + "    " + printable(describeVars(req.Vars)) + styleReset)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func describeVars(vars []binding) string {
	var parts []string
	for _, v := range vars {
		value := strings.ReplaceAll(v.Value, "\n", "⏎")
		if runes := []rune(value); len(runes) > 60 {
			value = string(runes[:59]) + "…"
		}
		parts = append(parts, v.Name+"="+value)
	}
	return strings.Join(parts, " ")
}
