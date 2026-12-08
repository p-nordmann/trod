package main

import "strings"

type hereDocument struct {
	word      string
	stripTabs bool
}

var (
	blockOpeners = map[string]bool{"if": true, "for": true, "while": true, "until": true, "case": true, "{": true, "begin": true, "switch": true}
	blockClosers = map[string]bool{"fi": true, "done": true, "esac": true, "}": true, "end": true}
	// After these words the next word is a command again.
	commandPrefixes = map[string]bool{"if": true, "then": true, "do": true, "else": true, "elif": true, "while": true, "until": true, "{": true, "begin": true, "!": true, "time": true, "not": true, "and": true, "or": true}
)

// shellBlockOpen reports whether text stops in the middle of a command: inside
// quotes, parentheses, a compound command such as if...fi or begin...end, or a
// here-document, or after a trailing | && || or \.
func shellBlockOpen(text string) bool {
	var (
		single, double, ansi bool
		depth, compound      int
		pending, bodies      []hereDocument
		continued            bool
		word                 strings.Builder
		arithmetic           []int
		quotedWord           bool
		commandStart         bool
	)
	endWord := func() {
		if word.Len() == 0 && !quotedWord {
			return
		}
		w := word.String()
		if commandStart && !quotedWord {
			if blockOpeners[w] {
				compound++
			}
			if blockClosers[w] && compound > 0 {
				compound--
			}
		}
		commandStart = commandStart && !quotedWord && commandPrefixes[w]
		word.Reset()
		quotedWord = false
	}
	for _, line := range strings.Split(text, "\n") {
		if len(bodies) > 0 {
			check := line
			if bodies[0].stripTabs {
				check = strings.TrimLeft(line, "\t")
			}
			if check == bodies[0].word {
				bodies = bodies[1:]
			}
			continue
		}
		continued = false
		if !single && !double && !ansi {
			commandStart = true
		}
		lastCode := -1
		for i := 0; i < len(line); i++ {
			ch := line[i]
			switch {
			case single:
				if ch == '\'' {
					single = false
				}
				lastCode = i
			case ansi:
				lastCode = i
				if ch == '\\' {
					i++
				} else if ch == '\'' {
					ansi = false
				}
			case double:
				lastCode = i
				if ch == '\\' {
					i++
				} else if ch == '"' {
					double = false
				}
			case ch == '\\':
				lastCode = i
				quotedWord = true
				if i == len(line)-1 {
					continued = true
				}
				i++
			case ch == '#' && word.Len() == 0 && !quotedWord:
				i = len(line)
			case ch == '$' && i+1 < len(line) && line[i+1] == '\'':
				ansi, quotedWord = true, true
				i++
				lastCode = i
			case ch == '\'':
				single, quotedWord = true, true
				lastCode = i
			case ch == '"':
				double, quotedWord = true, true
				lastCode = i
			case ch == '(' && i+1 < len(line) && line[i+1] == '(':
				endWord()
				arithmetic = append(arithmetic, depth)
				depth += 2
				i++
				lastCode = i
			case ch == '(' || ch == ')' || ch == ';' || ch == '|' || ch == '&':
				endWord()
				if ch == '(' {
					depth++
				} else if ch == ')' && depth > 0 {
					depth--
					if len(arithmetic) > 0 && depth == arithmetic[len(arithmetic)-1] {
						arithmetic = arithmetic[:len(arithmetic)-1]
					}
				}
				commandStart = true
				lastCode = i
			case strings.HasPrefix(line[i:], "<<<"):
				endWord()
				i += 2
				lastCode = i
			case ch == '<' && strings.HasPrefix(line[i:], "<<") && len(arithmetic) == 0:
				endWord()
				doc, end := parseHereDocument(line, i+2)
				if doc.word != "" {
					pending = append(pending, doc)
				}
				i = end - 1
				lastCode = i
			case ch == ' ' || ch == '\t' || ch == '<' || ch == '>':
				endWord()
				if ch != ' ' && ch != '\t' {
					lastCode = i
				}
			default:
				word.WriteByte(ch)
				lastCode = i
			}
		}
		if single || double || ansi {
			continue
		}
		endWord()
		code := line[:lastCode+1]
		if strings.HasSuffix(code, "|") || strings.HasSuffix(code, "&&") {
			continued = true
		}
		bodies = append(bodies, pending...)
		pending = nil
	}
	return single || double || ansi || depth > 0 || compound > 0 || len(bodies) > 0 || len(pending) > 0 || continued
}

func parseHereDocument(line string, i int) (hereDocument, int) {
	doc := hereDocument{}
	if i < len(line) && line[i] == '-' {
		doc.stripTabs = true
		i++
	}
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	var word strings.Builder
	for i < len(line) && !strings.ContainsRune(" \t;&|<>()", rune(line[i])) {
		switch line[i] {
		case '\'', '"':
			quote := line[i]
			i++
			for i < len(line) && line[i] != quote {
				word.WriteByte(line[i])
				i++
			}
			i++
		case '\\':
			i++
		default:
			word.WriteByte(line[i])
			i++
		}
	}
	doc.word = word.String()
	return doc, i
}
