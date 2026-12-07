// Package codehl colors the text of a file as code: the tokens of the
// language MyGo's editor knows for its name, in the code colors of the
// window's theme, which are the ones the file editor shows. Views that
// show a file's text read-only use it, as the Compose configuration sheet
// does.
package codehl

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Spans returns text as the spans of its code in the language of the file
// named name, in the colors of th: a span for each run of a line that is
// of one kind of token, and a newline between the lines. The spans
// together are text, whatever it holds, and there is always one of them.
//
// Text of a language MyGo knows none for, as of a name that says nothing
// of one, is one span in the text's own color; so is what the tokenizer
// leaves of a line untouched.
func Spans(text, name string, th *editor.Theme) []ui.Span {
	lang := editor.LanguageFor(name)
	if text == "" || lang == nil || lang.Tokenizer == nil { // of the languages MyGo knows, HTML has no tokenizer
		return []ui.Span{{Text: text, Color: th.Text}}
	}
	var (
		spans []ui.Span
		toks  []editor.Token
		state uint64 // what the line before this one ended in, as a comment or a string it is still in
	)
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			spans = append(spans, ui.Span{Text: "\n"})
		}
		toks, state = lang.Tokenizer.Tokenize(line, state, toks[:0])
		start := 0
		for _, t := range toks {
			end := min(t.End, len(line))
			if end <= start {
				continue
			}
			spans = append(spans, tokenSpan(line[start:end], t.Kind, th))
			start = end
		}
		if start < len(line) {
			spans = append(spans, ui.Span{Text: line[start:], Color: th.Text})
		}
	}
	return spans
}

// tokenSpan is text of the kind k in the style th gives that kind.
func tokenSpan(text string, k editor.TokenKind, th *editor.Theme) ui.Span {
	sp := ui.Span{Text: text, Color: th.TokenColor(k)}
	if s := th.Tokens[k]; s.Bold {
		sp.Weight = 600
	} else if s.Italic {
		sp.Italic = true
	}
	return sp
}
