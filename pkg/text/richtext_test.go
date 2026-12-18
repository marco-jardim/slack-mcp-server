package text

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/slack-go/slack"
)

func describeInline(els []slack.RichTextSectionElement) string {
	var parts []string
	for _, e := range els {
		var style *slack.RichTextSectionTextStyle
		var d string
		switch v := e.(type) {
		case *slack.RichTextSectionTextElement:
			d, style = fmt.Sprintf("T%q", v.Text), v.Style
		case *slack.RichTextSectionLinkElement:
			d, style = fmt.Sprintf("A%q|%q", v.URL, v.Text), v.Style
		case *slack.RichTextSectionUserElement:
			d, style = "U"+v.UserID, v.Style
		case *slack.RichTextSectionChannelElement:
			d, style = "C"+v.ChannelID, v.Style
		case *slack.RichTextSectionBroadcastElement:
			d = "B" + v.Range
		case *slack.RichTextSectionEmojiElement:
			d, style = "E"+v.Name, v.Style
		default:
			d = fmt.Sprintf("?%T", e)
		}
		if style != nil {
			for _, f := range []struct {
				on   bool
				name string
			}{{style.Bold, "+b"}, {style.Italic, "+i"}, {style.Strike, "+s"}, {style.Code, "+c"}} {
				if f.on {
					d += f.name
				}
			}
		}
		parts = append(parts, d)
	}
	return strings.Join(parts, " ")
}

func describeBlock(b *slack.RichTextBlock) string {
	if b == nil {
		return "<nil>"
	}
	var parts []string
	for _, e := range b.Elements {
		switch v := e.(type) {
		case *slack.RichTextSection:
			parts = append(parts, "S["+describeInline(v.Elements)+"]")
		case *slack.RichTextList:
			var items []string
			for _, it := range v.Elements {
				sec, ok := it.(*slack.RichTextSection)
				if !ok {
					items = append(items, fmt.Sprintf("?%T", it))
					continue
				}
				items = append(items, describeInline(sec.Elements))
			}
			parts = append(parts, fmt.Sprintf("L(%s,%d,%d)[%s]", v.Style, v.Indent, v.Offset, strings.Join(items, "; ")))
		case *slack.RichTextQuote:
			parts = append(parts, "Q["+describeInline(v.Elements)+"]")
		case *slack.RichTextPreformatted:
			parts = append(parts, "P["+describeInline(v.Elements)+"]")
		default:
			parts = append(parts, fmt.Sprintf("?%T", e))
		}
	}
	return strings.Join(parts, " ")
}

func richFromRaw(t *testing.T, raw string) string {
	t.Helper()
	blocks := ToRichTextBlocks(raw)
	if blocks == nil {
		return "<none>"
	}
	if len(blocks) != 1 {
		t.Fatalf("expected one block, got %d", len(blocks))
	}
	rt, ok := blocks[0].(*slack.RichTextBlock)
	if !ok {
		t.Fatalf("expected a rich_text block, got %T", blocks[0])
	}
	return describeBlock(rt)
}

func TestToRichTextBlocks(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"dash bullets", "- one\n- two", `L(bullet,0,0)[T"one"; T"two"]`},
		{"star and plus bullets", "* one\n+ two", `L(bullet,0,0)[T"one"; T"two"]`},
		{"native bullet character", "\u2022 one\n\u2022 two", `L(bullet,0,0)[T"one"; T"two"]`},
		{"ordered list", "1. one\n2. two\n3. three", `L(ordered,0,0)[T"one"; T"two"; T"three"]`},
		{"ordered list with paren", "1) one\n2) two", `L(ordered,0,0)[T"one"; T"two"]`},
		{"ordered list starting at 3", "3. c\n4. d", `L(ordered,0,2)[T"c"; T"d"]`},
		{"nested bullets two spaces", "- a\n  - b\n  - c\n- d", `L(bullet,0,0)[T"a"] L(bullet,1,0)[T"b"; T"c"] L(bullet,0,0)[T"d"]`},
		{"nested bullets four spaces", "- a\n    - b\n- c", `L(bullet,0,0)[T"a"] L(bullet,1,0)[T"b"] L(bullet,0,0)[T"c"]`},
		{"two nesting levels", "- a\n  - b\n    - c", `L(bullet,0,0)[T"a"] L(bullet,1,0)[T"b"] L(bullet,2,0)[T"c"]`},
		{"ordered list resumes with an offset", "1. a\n   - x\n2. b", `L(ordered,0,0)[T"a"] L(bullet,1,0)[T"x"] L(ordered,0,1)[T"b"]`},
		{"mixed paragraph and list", "Intro:\n- a\n- b\n\nOutro", `S[T"Intro:"] L(bullet,0,0)[T"a"; T"b"] S[T"Outro"]`},
		{"blank lines keep paragraphs apart", "one\n\ntwo\n- a", `S[T"one\n\ntwo"] L(bullet,0,0)[T"a"]`},
		{"bold and code inside items", "- **bold** and `code`\n- _it_ ~~gone~~", `L(bullet,0,0)[T"bold"+b T" and " T"code"+c; T"it"+i T" " T"gone"+s]`},
		{"nested styles", "- ***both***\n- **a `b` c**", `L(bullet,0,0)[T"both"+b+i; T"a "+b T"b"+b+c T" c"+b]`},
		{"links in items", "- [docs](https://example.com/a)\n- <https://x.io|site> and <https://y.io>", `L(bullet,0,0)[A"https://example.com/a"|"docs"; A"https://x.io"|"site" T" and " A"https://y.io"|""]`},
		{"mentions and emoji", "- hi <@U123> in <#C99|general> :tada: <!here>\n- x", `L(bullet,0,0)[T"hi " UU123 T" in " CC99 T" " Etada T" " Bhere; T"x"]`},
		{"escaped entities are decoded", "- a & b < c\n- x", `L(bullet,0,0)[T"a & b < c"; T"x"]`},
		{"code fence", "text\n```\nfoo\n  bar\n```\nafter", `S[T"text"] P[T"foo\n  bar"] S[T"after"]`},
		{"code fence with language", "```go\nx := 1 < 2\n```", `P[T"x := 1 < 2"]`},
		{"code fence keeps list syntax", "```\n- not a list\n```", `P[T"- not a list"]`},
		{"unterminated code fence", "```\nfoo\nbar", `P[T"foo\nbar"]`},
		{"quote", "> one\n> two\n\nafter", `Q[T"one\ntwo"] S[T"after"]`},
		{"quote with style", "> **note** here\nplain", `Q[T"note"+b T" here"] S[T"plain"]`},
		{"triple quote runs to the end", ">>> one\ntwo\n\nthree", `Q[T"one\ntwo\n\nthree"]`},
		{"heading becomes a bold section", "# Title\n\nbody text\n- a", `S[T"Title"+b T"\n"] S[T"body text"] L(bullet,0,0)[T"a"]`},
		{"second level heading", "## Part\n- a", `S[T"Part"+b] L(bullet,0,0)[T"a"]`},
		{"list continuation line", "- long item\n  continues\n- next", `L(bullet,0,0)[T"long item\ncontinues"; T"next"]`},
		{"HTML list", "<ul><li>a</li><li>b</li></ul>\nx", `L(bullet,0,0)[T"a"; T"b"] S[T"x"]`},
		{"single line is left alone", "- just one line", `<none>`},
		{"single heading line is left alone", "# Title", `<none>`},
		{"plain multiline text is left alone", "line one\nline two", `<none>`},
		{"styled multiline text is left alone", "*bold* line\n_italic_ line", `<none>`},
		{"snake_case and math stay literal", "- snake_case_name and 2*3*4\n- x", `L(bullet,0,0)[T"snake_case_name and 2*3*4"; T"x"]`},
		{"CRLF input", "- a\r\n- b", `L(bullet,0,0)[T"a"; T"b"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := richFromRaw(t, tc.in); got != tc.want {
				t.Errorf("ToRichTextBlocks(%q)\n got: %s\nwant: %s", tc.in, got, tc.want)
			}
		})
	}
}

// Text that is already native mrkdwn must convert to the same blocks as its Markdown form,
// and converting the sanitised text again must change nothing.
func TestToRichTextBlocksIsIdempotentOnNativeMrkdwn(t *testing.T) {
	inputs := []string{
		"Intro\n\u2022 *bold* item\n\u2022 <https://x.io|link>",
		"- **bold** item\n- [link](https://x.io)\n\n> quote\n\n```\ncode & more\n```",
		"1. a\n2. b\n   - c",
		"# Head\n- a & b",
	}
	for _, in := range inputs {
		once := richFromRaw(t, in)
		twice := richFromRaw(t, SanitizeSlackMrkdwn(in))
		if once == "<none>" || once != twice {
			t.Errorf("not idempotent for %q\n once: %s\ntwice: %s", in, once, twice)
		}
	}
}

func TestToRichTextBlocksJSONShape(t *testing.T) {
	blocks := ToRichTextBlocks("- a\n  - b\n1. c")
	raw, err := json.Marshal(blocks)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 1 || decoded[0]["type"] != "rich_text" {
		t.Fatalf("expected one rich_text block, got %s", raw)
	}
	els, _ := decoded[0]["elements"].([]any)
	if len(els) != 3 {
		t.Fatalf("expected 3 elements, got %s", raw)
	}
	for i, want := range []struct {
		style  string
		indent float64
	}{{"bullet", 0}, {"bullet", 1}, {"ordered", 0}} {
		el, _ := els[i].(map[string]any)
		if el["type"] != "rich_text_list" || el["style"] != want.style || el["indent"] != want.indent {
			t.Errorf("element %d: got %v, want rich_text_list %s indent %v", i, el, want.style, want.indent)
		}
	}
}
