package main

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// A preset finds candidates in output with pattern, and accepts a typed or
// picked answer with fits. With grouped, the first group that matched is the
// value, so quotes around it are left out.
type preset struct {
	description string
	pattern     *regexp.Regexp
	fits        func(answer string) bool
	grouped     bool
}

var presets = map[string]preset{
	"word": {
		"a single word",
		regexp.MustCompile(`\S+`),
		func(s string) bool { return strings.IndexFunc(s, unicode.IsSpace) < 0 },
		false,
	},
	"text": {
		"a line of text",
		regexp.MustCompile(`\S(?:.*\S)?`),
		func(s string) bool { return !strings.ContainsAny(s, "\n\r") },
		false,
	},
	"number": {
		"a number",
		regexp.MustCompile(`[-+]?[\w.]+`),
		regexp.MustCompile(`^[-+]?\d+(?:\.\d+)?$`).MatchString,
		false,
	},
	"ipv4": {
		"an IPv4 address",
		regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`),
		func(s string) bool {
			addr, err := netip.ParseAddr(s)
			return err == nil && addr.Is4()
		},
		false,
	},
	"mac": {
		"a MAC address",
		regexp.MustCompile(`\b[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5}\b`),
		func(s string) bool {
			mac, err := net.ParseMAC(s)
			return err == nil && len(mac) == 6
		},
		false,
	},
	"url": {
		"a URL",
		regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.-]*://[^\s'"<>()\[\]]*[^\s'"<>()\[\].,;:!?]`),
		func(s string) bool {
			u, err := url.Parse(s)
			return err == nil && u.Scheme != "" && strings.Contains(s, "://") && strings.IndexFunc(s, unicode.IsSpace) < 0
		},
		false,
	},
	"path": {
		"a file path",
		regexp.MustCompile(`"((?:~|\.\.?)?/[^"\n]*)"|'((?:~|\.\.?)?/[^'\n]*)'|(?:^|[\s=('"\[<,:])((?:~|\.\.?)?/(?:[^\s'"()\[\]<>:,;]*[^\s'"()\[\]<>:,;.])?)`),
		func(s string) bool { return strings.HasPrefix(s, "~") || strings.Contains(s, "/") },
		true,
	},
	"quoted": {
		"the text between quotes",
		regexp.MustCompile(`"([^"\n]+)"|'([^'\n]+)'`),
		func(string) bool { return true },
		true,
	},
}

func expectNames() string {
	var names []string
	for name := range presets {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// An expected format is a preset name, or a regular expression written as /re/.
func expectPreset(expect string) (preset, error) {
	if expect == "" {
		return presets["word"], nil
	}
	if p, ok := presets[expect]; ok {
		return p, nil
	}
	if len(expect) > 2 && strings.HasPrefix(expect, "/") && strings.HasSuffix(expect, "/") {
		re, err := regexp.Compile(expect[1 : len(expect)-1])
		if err != nil {
			return preset{}, fmt.Errorf("bad expect regex: %v", err)
		}
		whole := regexp.MustCompile(`^(?:` + re.String() + `)$`)
		return preset{"text matching " + expect, re, whole.MatchString, false}, nil
	}
	return preset{}, fmt.Errorf("unknown expect=%s: use %s, or /regex/", expect, expectNames())
}

func describeExpect(expect string) string {
	if expect == "" {
		return ""
	}
	p, err := expectPreset(expect)
	if err != nil {
		return ""
	}
	return p.description
}

func validateAnswer(expect, answer string) error {
	if strings.TrimSpace(answer) == "" {
		return fmt.Errorf("the answer is empty")
	}
	if expect == "" {
		return nil
	}
	p, err := expectPreset(expect)
	if err != nil {
		return err
	}
	if !p.fits(answer) {
		return fmt.Errorf("%q is not %s", answer, p.description)
	}
	return nil
}

type span struct{ line, start, end int }

// findCandidates lists the values an operator can pick in output, in reading
// order. Values that fit the expected format come first; when there are none,
// every word is offered so the operator can still point at something.
func findCandidates(lines []string, expect string) []span {
	p, err := expectPreset(expect)
	if err != nil {
		p = presets["word"]
	}
	found := matchSpans(lines, p)
	if len(found) == 0 && expect != "" && expect != "word" {
		found = matchSpans(lines, presets["word"])
	}
	return found
}

func matchSpans(lines []string, p preset) []span {
	var found []span
	for i, line := range lines {
		for _, m := range p.pattern.FindAllStringSubmatchIndex(line, -1) {
			start, end := m[0], m[1]
			for g := 2; p.grouped && g < len(m); g += 2 {
				if m[g] >= 0 {
					start, end = m[g], m[g+1]
					break
				}
			}
			if start == end || !p.fits(line[start:end]) {
				continue
			}
			found = append(found, span{i, start, end})
		}
	}
	return found
}
