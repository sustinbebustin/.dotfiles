package shell

import (
	"strings"
	"unicode"
)

// keywords open or close a compound command; a call read by roughCalls may
// have one in front of it (`do git push`, `then rm -rf x`).
var keywords = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true, "do": true, "done": true,
	"while": true, "until": true, "{": true, "}": true, "!": true, "time": true,
}

// roughCalls splits a command no parser accepted into its calls by hand:
// commands end at `;`, `&`, `|`, a newline or a parenthesis, and words at
// spaces, with quotes honoured. A word holding a `$` or a backtick is not
// literal. Redirect targets are dropped.
//
// It is a rough reading in both directions: a quote inside a here-document can
// hide the calls after it, and a here-document's body is read as calls. That
// suits what the calls are for, since a guarded command written out plainly is
// still found; and because the reading is marked inexact (Script.Exact,
// Call.VarsUnknown), no rule builds an exemption on it.
func roughCalls(src string) [][]Arg {
	var (
		calls   [][]Arg
		words   []Arg
		word    strings.Builder
		inWord  bool
		literal = true
		skip    bool // the word being read is a redirect target
	)
	endWord := func() {
		if inWord && !skip {
			words = append(words, Arg{Text: word.String(), Literal: literal})
		}
		if inWord {
			skip = false
		}
		word.Reset()
		inWord, literal = false, true
	}
	endCall := func() {
		endWord()
		skip = false
		for len(words) > 0 && words[0].Literal && keywords[words[0].Text] {
			words = words[1:]
		}
		if len(words) > 0 {
			calls = append(calls, splitAssignments(words))
		}
		words = nil
	}

	runes := []rune(src)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\' && i+1 < len(runes):
			i++
			if runes[i] != '\n' {
				word.WriteRune(runes[i])
				inWord = true
			}
		case r == '\'':
			inWord = true
			for i++; i < len(runes) && runes[i] != '\''; i++ {
				word.WriteRune(runes[i])
			}
		case r == '"':
			inWord = true
			for i++; i < len(runes) && runes[i] != '"'; i++ {
				switch {
				case runes[i] == '\\' && i+1 < len(runes):
					i++
				case runes[i] == '$' || runes[i] == '`':
					literal = false
				}
				word.WriteRune(runes[i])
			}
		case r == '$' || r == '`':
			inWord, literal = true, false
			word.WriteRune(r)
			if r == '`' {
				endCall()
			}
		case r == '#' && !inWord:
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			endCall()
		case r == '\n' || r == ';' || r == '&' || r == '|' || r == '(' || r == ')':
			if r == '&' && i > 0 && (runes[i-1] == '>' || runes[i-1] == '<') {
				continue
			}
			endCall()
		case r == '<' || r == '>':
			if inWord && strings.TrimFunc(word.String(), unicode.IsDigit) == "" {
				word.Reset()
				inWord = false
			}
			endWord()
			skip = true
		case unicode.IsSpace(r):
			endWord()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	endCall()
	return calls
}

// splitAssignments drops the `NAME=value` words in front of a call. Their
// values are not tracked; every call read this way has VarsUnknown set.
func splitAssignments(words []Arg) []Arg {
	for len(words) > 1 {
		name, _, assigns := strings.Cut(words[0].Text, "=")
		if !assigns || !isName(name) {
			break
		}
		words = words[1:]
	}
	return words
}
