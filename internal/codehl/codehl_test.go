package codehl

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// compose is a Compose file as a server has it: keys, a string, a number
// and a comment.
const compose = `services:
  web:
    image: nginx:1.27
    ports:
      - "80:80"
    # a comment
    retries: 3
`

// dark is the code theme of a dark window, its text a color of its own so
// that the spans of plain text can be told from those of tokens.
func dark() *editor.Theme {
	return editor.DefaultTheme(&ui.Theme{Dark: true, Text: ui.Hex("#112233")})
}

// joined is the text the spans make, which is what a view shows of them.
func joined(spans []ui.Span) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// find returns the span whose text is want, and whether there is one.
func find(spans []ui.Span, want string) (ui.Span, bool) {
	for _, s := range spans {
		if s.Text == want {
			return s, true
		}
	}
	return ui.Span{}, false
}

// sameColor reports whether a and b are the same color to draw.
func sameColor(a, b ui.Color) bool { return a.R == b.R && a.G == b.G && a.B == b.B && a.A == b.A }

// TestSpansKeepText checks that the spans of a text show all of it and
// nothing else, whatever the language: a view copies and searches what
// they hold.
func TestSpansKeepText(t *testing.T) {
	th := dark()
	for _, tc := range []struct{ name, text string }{
		{"docker-compose.yml", compose},
		{"docker-compose.yml", ""},
		{"docker-compose.yml", "\n\n"},
		{"docker-compose.yml", "no newline at the end"},
		{"app.py", "x = \"\"\"\n# not a comment\n\"\"\"\n"},
		{"notes.unknownext", compose},
	} {
		if got := joined(Spans(tc.text, tc.name, th)); got != tc.text {
			t.Errorf("Spans(%q, %q) shows %q", tc.text, tc.name, got)
		}
	}
}

// TestSpansColorsTokens checks that a Compose file's keys, strings,
// numbers and comments take the colors the theme gives their kind, and
// that the text between them keeps the theme's own.
func TestSpansColorsTokens(t *testing.T) {
	th := dark()
	spans := Spans(compose, "/srv/shop/docker-compose.yml", th)
	for _, tc := range []struct {
		text string
		kind editor.TokenKind
	}{
		{"services", editor.TokenProperty},
		{`"80:80"`, editor.TokenString},
		{"1.27", editor.TokenNumber},
		{"# a comment", editor.TokenComment},
	} {
		sp, ok := find(spans, tc.text)
		if !ok {
			t.Fatalf("no span of %q", tc.text)
		}
		if want := th.TokenColor(tc.kind); !sameColor(sp.Color, want) {
			t.Errorf("span %q is %v, want the color of its kind %v", tc.text, sp.Color, want)
		}
	}
	if sp, ok := find(spans, "      "); !ok || !sameColor(sp.Color, th.Text) {
		t.Errorf("the indentation is %v, want the text color %v", sp.Color, th.Text)
	}
}

// TestSpansCarryState checks that a line is tokenized in what the line
// before it left open: the middle of a string that runs over three lines
// is a string, though it starts with what else begins a comment.
func TestSpansCarryState(t *testing.T) {
	th := dark()
	spans := Spans("x = \"\"\"\n# not a comment\n\"\"\"\n", "app.py", th)
	sp, ok := find(spans, "# not a comment")
	if !ok {
		t.Fatal("no span of the middle line")
	}
	if want := th.TokenColor(editor.TokenString); !sameColor(sp.Color, want) {
		t.Errorf("the middle line is %v, want the color of a string %v", sp.Color, want)
	}
}

// TestSpansUnknownLanguage checks that text of a language MyGo knows none
// for is one span in the text's own color.
func TestSpansUnknownLanguage(t *testing.T) {
	th := dark()
	spans := Spans(compose, "notes.unknownext", th)
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want one", len(spans))
	}
	if spans[0].Text != compose || !sameColor(spans[0].Color, th.Text) {
		t.Errorf("got %q in %v, want the text in %v", spans[0].Text, spans[0].Color, th.Text)
	}
}

// TestSpansTokenStyle checks that a kind the theme styles bold or italic
// is drawn so.
func TestSpansTokenStyle(t *testing.T) {
	th := dark()
	th.Tokens[editor.TokenComment] = editor.TokenStyle{Bold: true}
	th.Tokens[editor.TokenString] = editor.TokenStyle{Italic: true}
	spans := Spans(compose, "docker-compose.yml", th)
	if sp, ok := find(spans, "# a comment"); !ok || sp.Weight != 600 {
		t.Errorf("the comment has weight %d, want 600", sp.Weight)
	}
	if sp, ok := find(spans, `"80:80"`); !ok || !sp.Italic {
		t.Errorf("the string is not italic")
	}
}
