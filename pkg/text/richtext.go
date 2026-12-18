package text

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/slack-go/slack"
)

var (
	// richStructureRe finds the structure that makes a message worth sending as Block Kit
	// rich_text: list items (Markdown, numbered or the native bullet), headings, quotes
	// and code fences. It runs on the text the caller wrote.
	richStructureRe = regexp.MustCompile("(?m)^(?:[ \\t]*(?:[-+*\u2022]|\\d{1,9}[.)])[ \\t]+\\S|[ \\t]{0,3}#{1,6}[ \\t]+\\S|[ \\t]{0,3}>|[ \\t]*```)")
	// nativeBulletRe finds bullets in the sanitised text, which is where HTML lists show up.
	nativeBulletRe = regexp.MustCompile(`(?m)^[ \t]*\x{2022}[ \t]+\S`)

	listItemRe = regexp.MustCompile(`^([ \t]*)(?:([\x{2022}+*-])|(\d{1,9})[.)])[ \t]+(\S.*)$`)

	anchoredTokenRe = regexp.MustCompile(`^(?:` + slackTokenRe.String() + `)`)
	anchoredEmojiRe = regexp.MustCompile(`^:[A-Za-z0-9_+\-]+:`)

	entityUnescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
)

// ToRichTextBlocks converts structured Markdown, HTML or Slack mrkdwn into a single Block
// Kit rich_text block, so that Slack renders real lists, quotes and code blocks instead of
// text bullets. It returns nil when the text has no such structure, or when it is a single
// line: those messages keep going out as plain mrkdwn text.
func ToRichTextBlocks(raw string) []slack.Block {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.Contains(raw, "\n") {
		return nil
	}
	sanitized := SanitizeSlackMrkdwn(raw)
	if !richStructureRe.MatchString(raw) && !nativeBulletRe.MatchString(sanitized) {
		return nil
	}
	block := MarkdownToRichText(sanitized)
	if block == nil {
		return nil
	}
	return []slack.Block{block}
}

type listItem struct {
	level   int
	ordered bool
	num     int
	text    string
}

// MarkdownToRichText converts Slack mrkdwn (the output of SanitizeSlackMrkdwn) into a
// rich_text block:
//
//   - "• x", "- x", "* x" and "+ x" lines become rich_text_list (style bullet), "1. x"
//     lines style ordered; nesting follows the indentation (2 or 4 spaces, one level each);
//   - fenced code becomes rich_text_preformatted;
//   - "> " lines become rich_text_quote;
//   - a line that is one bold span (a converted heading) becomes its own rich_text_section;
//   - the remaining lines, blank lines included, form rich_text_section elements;
//   - *bold*, _italic_, ~strike~ and `code` become style flags, <url|label> a link element,
//     and mentions, broadcasts and :emoji: their native elements.
//
// It returns nil when the text yields no element.
func MarkdownToRichText(mrkdwn string) *slack.RichTextBlock {
	lines := strings.Split(strings.ReplaceAll(mrkdwn, "\r\n", "\n"), "\n")
	var elems []slack.RichTextElement
	var para []string

	emitSection := func(sec []string) {
		for len(sec) > 0 && sec[len(sec)-1] == "" {
			sec = sec[:len(sec)-1]
		}
		for len(sec) > 0 && sec[0] == "" {
			sec = sec[1:]
		}
		if len(sec) == 0 {
			return
		}
		if inline := parseInline(strings.Join(sec, "\n"), inlineStyle{}); len(inline) > 0 {
			elems = append(elems, slack.NewRichTextSection(inline...))
		}
	}
	flushPara := func() {
		var cur []string
		for _, l := range para {
			if isBoldOnlyLine(l) {
				emitSection(cur)
				cur = nil
				emitSection([]string{strings.TrimSpace(l)})
				continue
			}
			cur = append(cur, l)
		}
		emitSection(cur)
		para = nil
	}

	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			if len(para) > 0 && para[len(para)-1] != "" {
				para = append(para, "")
			}
			i++
		case strings.HasPrefix(trimmed, "```"):
			flushPara()
			var code []string
			code, i = readFence(lines, i)
			content := strings.TrimRight(entityUnescaper.Replace(strings.Join(code, "\n")), "\n")
			if strings.TrimSpace(content) != "" {
				elems = append(elems, &slack.RichTextPreformatted{
					RichTextSection: slack.RichTextSection{
						Type:     slack.RTEPreformatted,
						Elements: []slack.RichTextSectionElement{slack.NewRichTextSectionTextElement(content, nil)},
					},
				})
			}
		case strings.HasPrefix(trimmed, ">"):
			flushPara()
			var quote []string
			quote, i = readQuote(lines, i)
			for len(quote) > 0 && strings.TrimSpace(quote[len(quote)-1]) == "" {
				quote = quote[:len(quote)-1]
			}
			if inline := parseInline(strings.Join(quote, "\n"), inlineStyle{}); len(inline) > 0 {
				elems = append(elems, &slack.RichTextQuote{Type: slack.RTEQuote, Elements: inline})
			}
		case listItemRe.MatchString(line):
			flushPara()
			var items []listItem
			items, i = readList(lines, i)
			elems = append(elems, buildLists(items)...)
		default:
			para = append(para, strings.TrimRight(line, " \t"))
			i++
		}
	}
	flushPara()

	if len(elems) == 0 {
		return nil
	}
	// Two sections in a row would run together; keep the line break between them.
	for k := 0; k+1 < len(elems); k++ {
		first, ok1 := elems[k].(*slack.RichTextSection)
		_, ok2 := elems[k+1].(*slack.RichTextSection)
		if ok1 && ok2 {
			first.Elements = append(first.Elements, slack.NewRichTextSectionTextElement("\n", nil))
		}
	}
	return slack.NewRichTextBlock("", elems...)
}

// readFence reads a fenced code block that opens on lines[start] and returns its lines and
// the index of the line after it. An unterminated fence runs to the end of the text.
func readFence(lines []string, start int) ([]string, int) {
	rest := strings.TrimPrefix(strings.TrimSpace(lines[start]), "```")
	if strings.HasSuffix(rest, "```") {
		return []string{strings.TrimSuffix(rest, "```")}, start + 1
	}
	var code []string
	if rest != "" {
		code = append(code, rest)
	}
	i := start + 1
	for i < len(lines) {
		l := lines[i]
		i++
		if t := strings.TrimRight(l, " \t"); strings.HasSuffix(t, "```") {
			if before := strings.TrimSuffix(t, "```"); strings.TrimSpace(before) != "" {
				code = append(code, before)
			}
			break
		}
		code = append(code, l)
	}
	return code, i
}

// readQuote reads consecutive "> " lines. A ">>>" line quotes everything after it.
func readQuote(lines []string, start int) ([]string, int) {
	var quote []string
	triple := false
	i := start
	for i < len(lines) {
		t := strings.TrimLeft(lines[i], " \t")
		if !triple && !strings.HasPrefix(t, ">") {
			break
		}
		if strings.HasPrefix(t, ">>>") {
			triple = true
		}
		if triple && !strings.HasPrefix(t, ">") {
			quote = append(quote, lines[i])
		} else {
			quote = append(quote, quoteMarkRe.ReplaceAllString(t, ""))
		}
		i++
	}
	return quote, i
}

func indentWidth(ws string) int {
	w := 0
	for _, r := range ws {
		if r == '\t' {
			w += 4
		} else {
			w++
		}
	}
	return w
}

// readList reads consecutive list lines. An indented line without a marker continues the
// previous item.
func readList(lines []string, start int) ([]listItem, int) {
	var items []listItem
	var stack []int
	i := start
	for i < len(lines) {
		l := lines[i]
		if m := listItemRe.FindStringSubmatch(l); m != nil {
			w := indentWidth(m[1])
			for len(stack) > 0 && stack[len(stack)-1] > w {
				stack = stack[:len(stack)-1]
			}
			if len(stack) == 0 || stack[len(stack)-1] < w {
				stack = append(stack, w)
			}
			item := listItem{level: len(stack) - 1, ordered: m[3] != "", text: m[4]}
			if item.ordered {
				item.num, _ = strconv.Atoi(m[3])
			}
			items = append(items, item)
			i++
			continue
		}
		t := strings.TrimSpace(l)
		lead := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		if len(items) > 0 && t != "" && indentWidth(lead) >= 2 &&
			!strings.HasPrefix(t, "```") && !strings.HasPrefix(t, ">") {
			items[len(items)-1].text += "\n" + t
			i++
			continue
		}
		break
	}
	return items, i
}

// buildLists groups items into rich_text_list elements: one element for each run of items
// with the same style and indent. An ordered run that resumes after a nested list gets an
// offset so Slack keeps counting.
func buildLists(items []listItem) []slack.RichTextElement {
	var out []slack.RichTextElement
	var cur *slack.RichTextList
	counts := map[int]int{}
	styles := map[int]slack.RichTextListElementType{}
	for _, it := range items {
		style := slack.RTEListBullet
		if it.ordered {
			style = slack.RTEListOrdered
		}
		for lvl := range counts {
			if lvl > it.level {
				delete(counts, lvl)
				delete(styles, lvl)
			}
		}
		if prev, ok := styles[it.level]; ok && prev != style {
			delete(counts, it.level)
		}
		styles[it.level] = style
		if _, ok := counts[it.level]; !ok {
			counts[it.level] = 0
			if it.ordered && it.num > 1 {
				counts[it.level] = it.num - 1
			}
		}
		if cur == nil || cur.Style != style || cur.Indent != it.level {
			cur = slack.NewRichTextList(style, it.level)
			if it.ordered {
				cur.Offset = counts[it.level]
			}
			out = append(out, cur)
		}
		counts[it.level]++
		cur.Elements = append(cur.Elements, slack.NewRichTextSection(parseInline(it.text, inlineStyle{})...))
	}
	return out
}

type inlineStyle struct {
	bold, italic, strike, code bool
}

func (s inlineStyle) ptr() *slack.RichTextSectionTextStyle {
	if s == (inlineStyle{}) {
		return nil
	}
	return &slack.RichTextSectionTextStyle{Bold: s.bold, Italic: s.italic, Strike: s.strike, Code: s.code}
}

// isBoldOnlyLine reports whether the line is exactly one bold span: a converted heading.
func isBoldOnlyLine(l string) bool {
	t := strings.TrimSpace(l)
	return len(t) >= 3 && t[0] == '*' && findClose(t, 0, '*') == len(t)-1
}

// parseInline converts inline mrkdwn into rich_text section elements.
func parseInline(s string, st inlineStyle) []slack.RichTextSectionElement {
	var out []slack.RichTextSectionElement
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, slack.NewRichTextSectionTextElement(entityUnescaper.Replace(buf.String()), st.ptr()))
			buf.Reset()
		}
	}
	for i := 0; i < len(s); {
		if n := protectedLen(s, i); n > 0 {
			flush()
			out = append(out, protectedElement(s[i:i+n], st))
			i += n
			continue
		}
		if c := s[i]; c == '*' || c == '_' || c == '~' {
			if k := findClose(s, i, c); k > 0 {
				flush()
				ns := st
				switch c {
				case '*':
					ns.bold = true
				case '_':
					ns.italic = true
				default:
					ns.strike = true
				}
				out = append(out, parseInline(s[i+1:k], ns)...)
				i = k + 1
				continue
			}
		}
		buf.WriteByte(s[i])
		i++
	}
	flush()
	return out
}

// protectedLen returns the length of the code span, Slack token or emoji that starts at
// s[k], or 0 when none does. Their content is never read as styling.
func protectedLen(s string, k int) int {
	switch s[k] {
	case '`':
		if end := strings.IndexByte(s[k+1:], '`'); end > 0 && !strings.Contains(s[k+1:k+1+end], "\n") {
			return end + 2
		}
	case '<':
		if loc := anchoredTokenRe.FindStringIndex(s[k:]); loc != nil {
			return loc[1]
		}
	case ':':
		if k > 0 {
			if r, _ := utf8.DecodeLastRuneInString(s[:k]); isWordRune(r) {
				return 0
			}
		}
		if loc := anchoredEmojiRe.FindStringIndex(s[k:]); loc != nil {
			return loc[1]
		}
	}
	return 0
}

func protectedElement(tok string, st inlineStyle) slack.RichTextSectionElement {
	switch tok[0] {
	case '`':
		cs := st
		cs.code = true
		return slack.NewRichTextSectionTextElement(entityUnescaper.Replace(tok[1:len(tok)-1]), cs.ptr())
	case ':':
		return slack.NewRichTextSectionEmojiElement(tok[1:len(tok)-1], 0, st.ptr())
	}
	body := tok[1 : len(tok)-1]
	head, label, hasLabel := strings.Cut(body, "|")
	switch {
	case strings.HasPrefix(head, "@"):
		return slack.NewRichTextSectionUserElement(head[1:], st.ptr())
	case strings.HasPrefix(head, "#"):
		return slack.NewRichTextSectionChannelElement(head[1:], st.ptr())
	case strings.HasPrefix(head, "!subteam^"):
		return slack.NewRichTextSectionUserGroupElement(strings.TrimPrefix(head, "!subteam^"))
	case head == "!here" || head == "!channel" || head == "!everyone":
		return slack.NewRichTextSectionBroadcastElement(head[1:])
	case strings.HasPrefix(head, "!"):
		// !date and other specials: the label is the readable fallback.
		if hasLabel {
			return slack.NewRichTextSectionTextElement(entityUnescaper.Replace(label), st.ptr())
		}
		return slack.NewRichTextSectionTextElement(tok, st.ptr())
	}
	return slack.NewRichTextSectionLinkElement(head, entityUnescaper.Replace(label), st.ptr())
}

// findClose returns the index of the delimiter that closes the span opened at s[i], or -1.
// A span opens after a non-word rune, holds no line break, starts and ends on a non-space
// and closes before a non-word rune, so snake_case and 2*3*4 stay literal.
func findClose(s string, i int, delim byte) int {
	if i+1 >= len(s) || s[i+1] == delim || s[i+1] == ' ' || s[i+1] == '\t' || s[i+1] == '\n' {
		return -1
	}
	if i > 0 {
		if r, _ := utf8.DecodeLastRuneInString(s[:i]); isWordRune(r) || r == rune(delim) {
			return -1
		}
	}
	for k := i + 1; k < len(s); {
		if s[k] == '\n' {
			return -1
		}
		if n := protectedLen(s, k); n > 0 {
			k += n
			continue
		}
		if s[k] == delim && s[k-1] != ' ' && s[k-1] != '\t' {
			if k+1 == len(s) {
				return k
			}
			if r, _ := utf8.DecodeRuneInString(s[k+1:]); !isWordRune(r) {
				return k
			}
		}
		k++
	}
	return -1
}
